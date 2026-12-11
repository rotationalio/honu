package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/server/response"
	"go.rtnl.ai/honu/pkg/tracing"
)

// An internal error whose message must never be sent to the client.
var errSecret = errors.New("bbolt: secret internal detail")

const (
	acceptJSON = "application/json"
	acceptLani = "application/honu+lani"
)

func TestFunc(t *testing.T) {
	tests := []struct {
		name    string
		handler Func
		accept  string
		status  int
		message string // the error message in the reply, empty if no error is rendered
		body    string // the raw body, checked when no error is rendered
		logged  []string
	}{
		{
			name: "no error",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				render.Text(http.StatusOK, w, "ok")
				return nil
			},
			accept: acceptJSON,
			status: http.StatusOK,
			body:   "ok\n",
		},
		{
			name: "status error json",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				return errors.ErrNoCollection
			},
			accept:  acceptJSON,
			status:  http.StatusNotFound,
			message: errors.ErrNoCollection.Reply.Error,
		},
		{
			name: "status error lani",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				return errors.ErrNoCollection
			},
			accept:  acceptLani,
			status:  http.StatusNotFound,
			message: errors.ErrNoCollection.Reply.Error,
		},
		{
			name: "plain error json",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				return errSecret
			},
			accept:  acceptJSON,
			status:  http.StatusInternalServerError,
			message: errors.ErrInternal.Reply.Error,
			logged:  []string{"internal server error", errSecret.Error()},
		},
		{
			name: "plain error lani",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				return errSecret
			},
			accept:  acceptLani,
			status:  http.StatusInternalServerError,
			message: errors.ErrInternal.Reply.Error,
			logged:  []string{"internal server error", errSecret.Error()},
		},
		{
			name: "error after response started",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				render.Text(http.StatusOK, w, "partial")
				return errSecret
			},
			accept: acceptJSON,
			status: http.StatusOK,
			body:   "partial\n",
			logged: []string{"handler error after response started", errSecret.Error()},
		},
		{
			name: "panic json",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				panic("secret panic detail")
			},
			accept:  acceptJSON,
			status:  http.StatusInternalServerError,
			message: errors.ErrInternal.Reply.Error,
			logged:  []string{"recovered from panic in handler", "secret panic detail", "goroutine"},
		},
		{
			name: "panic lani",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				panic("secret panic detail")
			},
			accept:  acceptLani,
			status:  http.StatusInternalServerError,
			message: errors.ErrInternal.Reply.Error,
			logged:  []string{"recovered from panic in handler", "secret panic detail", "goroutine"},
		},
		{
			name: "panic after response started",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				render.Text(http.StatusOK, w, "partial")
				panic("secret panic detail")
			},
			accept: acceptJSON,
			status: http.StatusOK,
			body:   "partial\n",
			logged: []string{"recovered from panic in handler", "secret panic detail", "goroutine"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set(render.Accept, tc.accept)
			tc.handler.ServeHTTP(w, r)

			rep := w.Result()
			body, err := io.ReadAll(rep.Body)
			require.NoError(t, err, "could not read the response body")
			require.Equal(t, tc.status, rep.StatusCode, "the response should have the expected status code")
			require.NotContains(t, string(body), "secret", "internal error details must never be sent to the client")

			if tc.message != "" {
				reply := decodeReply(t, tc.accept, rep.Header.Get(render.ContentType), body)
				require.False(t, reply.Success, "an error reply should not be successful")
				require.Equal(t, tc.message, reply.Error, "the reply should contain the expected error message")
			} else {
				require.Equal(t, tc.body, string(body), "no second response should be written after the response started")
			}

			if len(tc.logged) == 0 {
				require.Empty(t, logs.String(), "nothing should be logged when no internal error occurs")
			}
			for _, expected := range tc.logged {
				require.Contains(t, logs.String(), expected, "the log should contain the details of the error")
			}
		})
	}
}

func TestFuncKeepsServingAfterPanic(t *testing.T) {
	captureLogs(t)

	mux := http.NewServeMux()
	mux.Handle("GET /panic", Func(func(w http.ResponseWriter, r *http.Request) error {
		panic("handler failed")
	}))
	mux.Handle("GET /ok", Func(func(w http.ResponseWriter, r *http.Request) error {
		render.Text(http.StatusOK, w, "ok")
		return nil
	}))

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	rep, err := srv.Client().Get(srv.URL + "/panic")
	require.NoError(t, err, "a recovered panic should still send a response")
	rep.Body.Close()
	require.Equal(t, http.StatusInternalServerError, rep.StatusCode, "a panic should be returned as a 500")

	rep, err = srv.Client().Get(srv.URL + "/ok")
	require.NoError(t, err, "the server should keep serving after a panic")
	rep.Body.Close()
	require.Equal(t, http.StatusOK, rep.StatusCode, "the next request should succeed after a panic")
}

func TestFuncAbortHandler(t *testing.T) {
	captureLogs(t)

	h := Func(func(w http.ResponseWriter, r *http.Request) error {
		panic(http.ErrAbortHandler)
	})

	require.PanicsWithValue(t, http.ErrAbortHandler, func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}, "http.ErrAbortHandler should be re-raised so that net/http aborts the response")
}

// wrapper is a response writer that wraps another, as other middleware might.
type wrapper struct {
	http.ResponseWriter
}

func (w *wrapper) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestFuncUsesRootRecorder(t *testing.T) {
	logs := captureLogs(t)

	// The handler writes through a wrapper around the root recorder, as it would with
	// middleware between the two. The adapter must see that the response has started.
	root := response.New(httptest.NewRecorder())
	h := Func(func(w http.ResponseWriter, r *http.Request) error {
		render.Text(http.StatusAccepted, w, "partial")
		return errSecret
	})

	h.ServeHTTP(&wrapper{root}, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusAccepted, root.Status(), "the root recorder should record the handler's status")
	require.Contains(t, logs.String(), "handler error after response started", "the adapter should use the root recorder to see the response started")
}

// Errors and panics are logged with the request ID, so that they can be found from the
// access log line of the request.
func TestFuncLogsRequestID(t *testing.T) {
	tests := []struct {
		name    string
		handler Func
	}{
		{
			name: "plain error",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				return errSecret
			},
		},
		{
			name: "error after response started",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				render.Text(http.StatusOK, w, "partial")
				return errSecret
			},
		},
		{
			name: "panic",
			handler: func(w http.ResponseWriter, r *http.Request) error {
				panic("secret panic detail")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r = r.WithContext(tracing.WithRequestID(r.Context(), "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3"))
			tc.handler.ServeHTTP(httptest.NewRecorder(), r)

			entry := map[string]any{}
			require.NoError(t, json.Unmarshal(logs.Bytes(), &entry), "expected one JSON log line for the error")
			require.Equal(t, "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3", entry["request_id"], "expected the error to be logged with the request ID from the context")
		})
	}

	t.Run("no request ID", func(t *testing.T) {
		logs := captureLogs(t)
		tests[0].handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

		entry := map[string]any{}
		require.NoError(t, json.Unmarshal(logs.Bytes(), &entry), "expected one JSON log line for the error")
		require.NotContains(t, entry, "request_id", "expected no empty request_id when the context has no request ID")
	})
}

// Replaces the default logger with one that writes to a buffer for the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// Decodes an error reply from the body in the content type requested by accept.
func decodeReply(t *testing.T, accept, contentType string, body []byte) *api.Reply {
	t.Helper()
	reply := &api.Reply{}
	switch accept {
	case acceptLani:
		require.Equal(t, mime.HONU.ContentType(), contentType, "the error should be rendered as lani")
		require.NoError(t, lani.Unmarshal(body, reply), "the error body should be one lani frame")
	default:
		require.Equal(t, mime.JSON.ContentType(), contentType, "the error should be rendered as json")
		require.NoError(t, json.Unmarshal(body, reply), "the error body should be json")
	}
	return reply
}
