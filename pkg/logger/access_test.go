package logger_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server/response"
	"go.rtnl.ai/honu/pkg/tracing"
)

// A Google Cloud Logging latency: seconds with nine fractional digits.
var latencyFormat = regexp.MustCompile(`^\d+\.\d{9}s$`)

func TestAccessLog(t *testing.T) {
	tests := []struct {
		name      string
		handler   http.HandlerFunc
		status    int
		size      string
		level     string
		requestID string // the request ID on the context, empty for none
		pattern   string // the pattern recorded by the server, empty for none
	}{
		{
			name: "ok",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, "hello")
			},
			status:    http.StatusOK,
			size:      "5",
			level:     logger.InfoLevelName,
			requestID: "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3",
			pattern:   "GET /v1/status",
		},
		{
			name:      "no body",
			handler:   func(w http.ResponseWriter, r *http.Request) {},
			status:    http.StatusOK,
			size:      "0",
			level:     logger.InfoLevelName,
			requestID: "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3",
		},
		{
			name: "redirect",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusMovedPermanently)
			},
			status:    http.StatusMovedPermanently,
			size:      "0",
			level:     logger.InfoLevelName,
			requestID: "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3",
		},
		{
			name: "client error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "not found", http.StatusNotFound)
			},
			status:    http.StatusNotFound,
			size:      "10",
			level:     logger.WarnLevelName,
			requestID: "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3",
			pattern:   "GET /v1/collections/{collectionID}",
		},
		{
			name: "server error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "oops", http.StatusInternalServerError)
			},
			status:    http.StatusInternalServerError,
			size:      "5",
			level:     logger.ErrorLevelName,
			requestID: "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3",
		},
		{
			name: "no request ID",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, "hello")
			},
			status: http.StatusOK,
			size:   "5",
			level:  logger.InfoLevelName,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureAccessLog(t, logger.LevelInfo, false)

			r := httptest.NewRequest(http.MethodGet, "/v1/status?verbose=true", nil)
			r.Header.Set("User-Agent", "HonuDB API Client/v1")
			if tc.requestID != "" {
				r = r.WithContext(tracing.WithRequestID(r.Context(), tc.requestID))
			}

			// The server installs the recorder at the root and records the pattern
			// when the router matches a route.
			rec := response.New(httptest.NewRecorder())
			rec.SetPattern(tc.pattern)
			logger.AccessLog(tc.handler).ServeHTTP(rec, r)

			entry := parseOneRecord(t, buf)
			require.Equal(t, tc.level, entry["level"], "expected the level to follow the status code")
			require.Equal(t, fmt.Sprintf("GET /v1/status %d", tc.status), entry["msg"], "expected a readable summary of the request as the message")
			require.Equal(t, tc.pattern, entry[logger.RoutePatternKey], "expected the route pattern recorded by the server")
			require.NotContains(t, entry, logger.AbortedKey, "expected aborted only on requests whose handler panicked")

			if tc.requestID != "" {
				require.Equal(t, tc.requestID, entry[logger.RequestIDKey], "expected the request ID from the context")
			} else {
				require.NotContains(t, entry, logger.RequestIDKey, "expected no empty request ID when the context has none")
			}

			httpRequest, ok := entry[logger.HTTPRequestKey].(map[string]any)
			require.True(t, ok, "expected the request attributes to be grouped as an object")
			require.Equal(t, http.MethodGet, httpRequest["requestMethod"], "expected the request method")
			require.Equal(t, "/v1/status?verbose=true", httpRequest["requestUrl"], "expected the request URL with its query")
			require.Equal(t, float64(tc.status), httpRequest["status"], "expected the status code recorded by the recorder")
			require.Equal(t, tc.size, httpRequest["responseSize"], "expected the bytes written as a string, as Cloud Logging expects for int64")
			require.Equal(t, "HonuDB API Client/v1", httpRequest["userAgent"], "expected the user agent")
			require.Equal(t, r.RemoteAddr, httpRequest["remoteIp"], "expected the remote address of the client")
			require.Equal(t, "HTTP/1.1", httpRequest["protocol"], "expected the protocol of the request")
			require.Regexp(t, latencyFormat, httpRequest["latency"], "expected the latency in the Cloud Logging duration format")
		})
	}
}

// AccessLog installs a recorder if the root of the handler chain has none, so that it
// can still read the status and size.
func TestAccessLogWithoutRecorder(t *testing.T) {
	buf := captureAccessLog(t, logger.LevelInfo, false)

	h := logger.AccessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusTeapot)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/tea", nil))

	require.Equal(t, http.StatusTeapot, w.Code, "expected the response to reach the client through the recorder")
	httpRequest := parseOneRecord(t, buf)[logger.HTTPRequestKey].(map[string]any)
	require.Equal(t, float64(http.StatusTeapot), httpRequest["status"], "expected the status from the recorder that AccessLog installed")
	require.Equal(t, "5", httpRequest["responseSize"], "expected the size from the recorder that AccessLog installed")
}

// A request whose handler panics is logged, and the panic is not recovered so that
// net/http can abort the response.
func TestAccessLogAborted(t *testing.T) {
	buf := captureAccessLog(t, logger.LevelInfo, false)

	// The level set by the handler must not hide an aborted request.
	h := logger.AccessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger.SetAccessLevel(r.Context(), logger.LevelTrace)
		panic(http.ErrAbortHandler)
	}))

	require.PanicsWithValue(t, http.ErrAbortHandler, func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/status", nil))
	}, "expected the panic to continue to net/http")

	entry := parseOneRecord(t, buf)
	require.Equal(t, logger.ErrorLevelName, entry["level"], "expected an aborted request to be logged as an error")
	require.Equal(t, true, entry[logger.AbortedKey], "expected the record to show that the request was aborted")
}

// A handler can set the level of its access log record, which replaces the level chosen
// from the status code.
func TestAccessLogLevel(t *testing.T) {
	tests := []struct {
		name   string
		levels []slog.Level // the levels the handler sets, in order
		status int
		level  string
	}{
		{"default ok", nil, http.StatusOK, logger.InfoLevelName},
		{"default client error", nil, http.StatusNotFound, logger.WarnLevelName},
		{"default server error", nil, http.StatusServiceUnavailable, logger.ErrorLevelName},
		{"debug", []slog.Level{logger.LevelDebug}, http.StatusOK, logger.DebugLevelName},
		{"trace", []slog.Level{logger.LevelTrace}, http.StatusOK, logger.TraceLevelName},
		{"trace on server error", []slog.Level{logger.LevelTrace}, http.StatusServiceUnavailable, logger.TraceLevelName},
		{"info on client error", []slog.Level{logger.LevelInfo}, http.StatusNotFound, logger.InfoLevelName},
		{"last level set", []slog.Level{logger.LevelDebug, logger.LevelWarn}, http.StatusOK, logger.WarnLevelName},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureAccessLog(t, logger.LevelTrace, false)

			h := logger.AccessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for _, lvl := range tc.levels {
					require.True(t, logger.SetAccessLevel(r.Context(), lvl), "expected the handler to be able to set its level inside AccessLog")
				}
				w.WriteHeader(tc.status)
			}))
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/status", nil))

			require.Equal(t, tc.level, parseOneRecord(t, buf)["level"], "expected the level set by the handler, or the level for the status code if none")
		})
	}

	t.Run("filtered", func(t *testing.T) {
		buf := captureAccessLog(t, logger.LevelInfo, false)

		h := logger.AccessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			logger.SetAccessLevel(r.Context(), logger.LevelTrace)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/readyz", nil))

		require.Empty(t, buf.String(), "expected a request logged at the trace level to be dropped by an info level logger")
	})

	t.Run("outside access log", func(t *testing.T) {
		ok := logger.SetAccessLevel(httptest.NewRequest(http.MethodGet, "/", nil).Context(), logger.LevelTrace)
		require.False(t, ok, "expected SetAccessLevel to report that the request is not logged by AccessLog")
	})
}

// With Google Cloud Logging, the severity is rewritten and the request attributes stay
// grouped under httpRequest, which Cloud Logging shows as the request of the entry.
func TestAccessLogGoogle(t *testing.T) {
	buf := captureAccessLog(t, logger.LevelInfo, true)

	h := logger.AccessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/geese", nil))

	entry := parseOneRecord(t, buf)
	require.Equal(t, logger.GCPWarningLevel, entry[logger.GCPFieldKeySeverity], "expected a client error to have the warning severity")
	require.Equal(t, "GET /v1/geese 404", entry[logger.GCPFieldKeyMsg], "expected the summary in the Cloud Logging message field")

	httpRequest, ok := entry[logger.HTTPRequestKey].(map[string]any)
	require.True(t, ok, "expected the request attributes under httpRequest")
	require.Equal(t, float64(http.StatusNotFound), httpRequest["status"], "expected the status in the Cloud Logging field")
}

// Replaces the global logger with one that writes JSON at the level to a buffer for
// the test, with Google Cloud Logging field names if google is true.
func captureAccessLog(t *testing.T, lvl slog.Level, google bool) *bytes.Buffer {
	t.Helper()
	restoreGlobal(t)

	buf := &bytes.Buffer{}
	slog.SetDefault(logger.New(buf, testConfig(lvl, false, google)))
	return buf
}

// Requires that exactly one record was written to the buffer and returns it.
func parseOneRecord(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 1, "expected exactly one access log record for the request")
	return parseJSON(t, buf)
}
