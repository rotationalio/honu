package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/middleware"
	"go.rtnl.ai/honu/pkg/server/response"
	"go.rtnl.ai/honu/pkg/tracing"
	"go.rtnl.ai/ulid"
)

// A request that matches no route receives a 404, and a request for a known path with
// the wrong method receives a 405 with the Allow header, in the requested content type.
func TestUnmatchedRoutes(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)

	tests := []struct {
		name        string
		method      string
		path        string
		accept      string
		contentType string
		status      int
		message     string
		allow       string // the Allow header, empty if it should not be sent
	}{
		{"NotFoundJSON", http.MethodGet, "/v1/geese", "application/json", mime.JSON.ContentType(), http.StatusNotFound, errors.ErrRouteNotFound.Message, ""},
		{"NotFoundLani", http.MethodGet, "/v1/geese", "application/honu+lani", mime.HONU.ContentType(), http.StatusNotFound, errors.ErrRouteNotFound.Message, ""},
		{"NotFoundDefault", http.MethodGet, "/nope", "", mime.JSON.ContentType(), http.StatusNotFound, errors.ErrRouteNotFound.Message, ""},
		{"NotFoundNested", http.MethodGet, clctPath + "/ducks/geese", "application/json", mime.JSON.ContentType(), http.StatusNotFound, errors.ErrRouteNotFound.Message, ""},
		{"NotAllowedJSON", http.MethodDelete, clctPath, "application/json", mime.JSON.ContentType(), http.StatusMethodNotAllowed, errors.ErrMethodNotAllowed.Message, "GET, HEAD, POST"},
		{"NotAllowedLani", http.MethodDelete, clctPath, "application/honu+lani", mime.HONU.ContentType(), http.StatusMethodNotAllowed, errors.ErrMethodNotAllowed.Message, "GET, HEAD, POST"},
		{"NotAllowedCollection", http.MethodPost, clctPath + "/ducks", "application/json", mime.JSON.ContentType(), http.StatusMethodNotAllowed, errors.ErrMethodNotAllowed.Message, "DELETE, GET, HEAD, PUT"},
		{"NotAllowedStatus", http.MethodPost, "/v1/status", "application/json", mime.JSON.ContentType(), http.StatusMethodNotAllowed, errors.ErrMethodNotAllowed.Message, "GET, HEAD"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, srv.URL()+tc.path, nil)
			require.NoError(t, err, "could not create the request")
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}

			authorize(t, srv, req)
			rep, err := http.DefaultClient.Do(req)
			require.NoError(t, err, "expected the server to respond to an unmatched request")
			defer rep.Body.Close()

			require.Equal(t, tc.status, rep.StatusCode, "expected the status code for an unmatched request")
			require.Equal(t, tc.contentType, rep.Header.Get("Content-Type"), "expected the error in the requested content type")
			require.Equal(t, tc.allow, rep.Header.Get("Allow"), "expected the Allow header to list the methods of the path")

			body, err := io.ReadAll(rep.Body)
			require.NoError(t, err, "could not read the error body")

			reply := &api.Reply{}
			if tc.contentType == mime.HONU.ContentType() {
				require.NoError(t, lani.Unmarshal(body, reply), "expected the error body to be one lani frame")
			} else {
				require.NoError(t, json.Unmarshal(body, reply), "expected the error body to be JSON")
			}
			require.False(t, reply.Success, "expected the error reply not to be successful")
			require.Equal(t, tc.message, reply.Error, "expected the error message for an unmatched request")
		})
	}
}

// A request with a trailing slash is redirected to the route without it.
func TestTrailingSlash(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)

	// The client follows the redirect to the status route.
	rep, err := http.Get(srv.URL() + "/v1/status/")
	require.NoError(t, err, "expected the server to respond to a path with a trailing slash")
	defer rep.Body.Close()
	require.Equal(t, http.StatusOK, rep.StatusCode, "expected the redirect to reach the status route")
	require.Equal(t, "/v1/status", rep.Request.URL.Path, "expected the client to be redirected to the path without the trailing slash")

	// Without following, the redirect is permanent and keeps the query.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest(http.MethodGet, srv.URL()+clctPath+"/?q=ducks", nil)
	require.NoError(t, err, "could not create the request")
	authorize(t, srv, req)
	rep, err = client.Do(req)
	require.NoError(t, err, "expected the server to respond to a path with a trailing slash")
	defer rep.Body.Close()
	require.Equal(t, http.StatusMovedPermanently, rep.StatusCode, "expected a permanent redirect for a GET request")
	require.Equal(t, clctPath+"?q=ducks", rep.Header.Get("Location"), "expected the redirect to keep the query")
}

// What a middleware observed about a request after the handler returned.
type observed struct {
	found    bool
	status   int
	written  int64
	duration time.Duration
	pattern  string
}

// Returns a middleware that records what it can read about each request after calling
// the next handler, as the access log and metrics middleware will.
func observe(obs *observed) middleware.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r)

			rec := response.Find(w)
			*obs = observed{found: rec != nil}
			if rec != nil {
				obs.pattern = rec.Pattern()
				obs.status = rec.Status()
				obs.written = rec.Written()
				obs.duration = rec.Duration()
			}
		})
	}
}

// A middleware at the root can read the status code, bytes written, duration, and
// route pattern of every request, whether or not it matches a route.
func TestMiddlewareObservesRequest(t *testing.T) {
	s, _ := newServer(t)
	s.SetStatus(true, true)

	// The test middleware is outside of the root handler, and the root handler reuses
	// the recorder installed here, so the middleware sees what the root records.
	obs := &observed{}
	h := response.Record(observe(obs)(s.rootHandler()))

	tests := []struct {
		name    string
		method  string
		path    string
		status  int
		pattern string
	}{
		{"Status", http.MethodGet, "/v1/status", http.StatusOK, "GET /v1/status"},
		{"Probe", http.MethodGet, "/readyz", http.StatusOK, "GET /readyz"},
		{"StatusError", http.MethodGet, clctPath + "/ducks", http.StatusNotFound, "GET /v1/db/{db}/clct/{clct}"},
		{"NotFound", http.MethodGet, "/v1/geese", http.StatusNotFound, ""},
		{"NotAllowed", http.MethodDelete, "/v1/status", http.StatusMethodNotAllowed, ""},
		{"Redirect", http.MethodGet, "/v1/status/", http.StatusMovedPermanently, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set("Accept", "application/json")
			authorize(t, s, r)
			h.ServeHTTP(w, r)

			require.Equal(t, tc.status, w.Code, "the response should have the expected status code")
			require.True(t, obs.found, "the middleware should find the recorder installed at the root")
			require.Equal(t, w.Code, obs.status, "the middleware should read the status code of the response")
			require.Equal(t, int64(w.Body.Len()), obs.written, "the middleware should read the number of bytes written")
			require.Positive(t, obs.written, "every response in the test has a body to count")
			require.Positive(t, obs.duration, "the middleware should read the duration of the request")
			require.Equal(t, tc.pattern, obs.pattern, "the middleware should read the route pattern, empty if no route matched")
		})
	}
}

// Every reply carries a request ID, including replies from middleware and for
// requests that match no route, and the client's request ID is reused.
func TestRequestIDHeader(t *testing.T) {
	s, _ := newServer(t)
	s.SetStatus(true, true)

	maintenance, _ := newServer(t, func(conf *config.Config) { conf.Maintenance = true })
	maintenance.SetStatus(true, true)

	tests := []struct {
		name   string
		server *Server
		method string
		path   string
		status int
	}{
		{"Status", s, http.MethodGet, "/v1/status", http.StatusOK},
		{"Probe", s, http.MethodGet, "/readyz", http.StatusOK},
		{"StatusError", s, http.MethodGet, clctPath + "/ducks", http.StatusNotFound},
		{"NotFound", s, http.MethodGet, "/v1/geese", http.StatusNotFound},
		{"NotAllowed", s, http.MethodDelete, "/v1/status", http.StatusMethodNotAllowed},
		{"Redirect", s, http.MethodGet, "/v1/status/", http.StatusMovedPermanently},
		{"Maintenance", maintenance, http.MethodGet, "/v1/status", http.StatusServiceUnavailable},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.server.rootHandler()

			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, tc.path, nil)
			authorize(t, tc.server, r)
			h.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, "the response should have the expected status code")
			_, err := ulid.Parse(w.Header().Get(tracing.RequestIDHeader))
			require.NoError(t, err, "expected a generated request ID when the client sends none")

			w = httptest.NewRecorder()
			r = httptest.NewRequest(tc.method, tc.path, nil)
			authorize(t, tc.server, r)
			r.Header.Set(tracing.RequestIDHeader, "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3")
			h.ServeHTTP(w, r)
			require.Equal(t, "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3", w.Header().Get(tracing.RequestIDHeader), "expected the client's request ID to be sent back")
		})
	}
}

// Every request writes exactly one access log line with its request ID and route
// pattern, including requests answered by middleware or that match no route.
func TestAccessLogOneLinePerRequest(t *testing.T) {
	s, _ := newServer(t)
	s.SetStatus(true, true)

	maintenance, _ := newServer(t, func(conf *config.Config) { conf.Maintenance = true })
	maintenance.SetStatus(true, true)

	tests := []struct {
		name    string
		server  *Server
		method  string
		path    string
		status  int
		pattern string
		level   string
	}{
		{"Status", s, http.MethodGet, "/v1/status", http.StatusOK, "GET /v1/status", logger.DebugLevelName},
		{"Healthz", s, http.MethodGet, "/healthz", http.StatusOK, "GET /healthz", logger.TraceLevelName},
		{"Livez", s, http.MethodGet, "/livez", http.StatusOK, "GET /livez", logger.TraceLevelName},
		{"Readyz", s, http.MethodGet, "/readyz", http.StatusOK, "GET /readyz", logger.TraceLevelName},
		{"StatusError", s, http.MethodGet, clctPath + "/ducks", http.StatusNotFound, "GET /v1/db/{db}/clct/{clct}", logger.WarnLevelName},
		{"NotFound", s, http.MethodGet, "/v1/geese", http.StatusNotFound, "", logger.WarnLevelName},
		{"NotAllowed", s, http.MethodDelete, "/v1/status", http.StatusMethodNotAllowed, "", logger.WarnLevelName},
		{"Redirect", s, http.MethodGet, "/v1/status/", http.StatusMovedPermanently, "", logger.InfoLevelName},
		{"Maintenance", maintenance, http.MethodGet, "/v1/status", http.StatusServiceUnavailable, "", logger.WarnLevelName},
		{"MaintenanceProbe", maintenance, http.MethodGet, "/readyz", http.StatusOK, "GET /readyz", logger.TraceLevelName},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// New configures the global logger, so the logs are captured after it.
			logs := captureLogs(t)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, tc.path, nil)
			authorize(t, tc.server, r)
			tc.server.rootHandler().ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, "the response should have the expected status code")

			var lines []map[string]any
			for line := range strings.Lines(logs.String()) {
				entry := map[string]any{}
				require.NoError(t, json.Unmarshal([]byte(line), &entry), "expected every log line to be JSON")
				if _, ok := entry[logger.HTTPRequestKey]; ok {
					lines = append(lines, entry)
				}
			}

			require.Len(t, lines, 1, "expected exactly one access log line for the request")
			require.Equal(t, w.Header().Get(tracing.RequestIDHeader), lines[0][logger.RequestIDKey], "expected the access log line to have the request ID sent to the client")
			require.Equal(t, tc.pattern, lines[0][logger.RoutePatternKey], "expected the route pattern, empty if no route matched")
			require.Equal(t, tc.level, lines[0]["level"], "expected the level set by the handler, or the level for the status code if none")

			httpRequest := lines[0][logger.HTTPRequestKey].(map[string]any)
			require.Equal(t, float64(tc.status), httpRequest["status"], "expected the access log to have the status sent to the client")
		})
	}
}

// Replaces the global logger with one that writes JSON at the trace level to a buffer,
// so that every access log record is captured.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(logger.New(buf, logger.Config{LogLevel: logger.LevelDecoder(logger.LevelTrace)}))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// Requests are served by the database named in the route, which is matched by its
// canonical name. An unknown database and the system database are not found, and
// databases with collections of the same name keep them apart.
func TestDatabaseRoutes(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)
	require.NoError(t, srv.dbs.Create(&metadata.Database{Name: "lagoon"}), "could not create the lagoon database")

	// Both databases get a ducks collection, with an object only in reef.
	jsonDoc := http.Header{"Content-Type": {"application/json"}}
	for _, db := range []string{"reef", "LAGOON"} {
		body := []byte(`{"name":"ducks"}`)
		requireStatus(t, doRequest(t, srv, http.MethodPost, "/v1/db/"+db+"/clct", body, jsonDoc), http.StatusCreated)
	}

	rep := doRequest(t, srv, http.MethodPost, "/v1/db/REEF/clct/Ducks/obj", []byte(`{"duck":1}`), jsonDoc)
	requireStatus(t, rep, http.StatusCreated)
	created := decodeMetadata(t, rep)

	t.Run("Independent", func(t *testing.T) {
		rep := doRequest(t, srv, http.MethodGet, "/v1/db/reef/clct/ducks/obj/"+created.ObjectID.String(), nil, nil)
		requireStatus(t, rep, http.StatusOK)
		require.JSONEq(t, `{"duck":1}`, string(readBody(t, rep)), "expected the object in the reef database")

		rep = doRequest(t, srv, http.MethodGet, "/v1/db/lagoon/clct/ducks/obj/"+created.ObjectID.String(), nil, nil)
		requireError(t, rep, errors.ErrNotFound)

		rep = doRequest(t, srv, http.MethodGet, "/v1/db/lagoon/clct/ducks/count", nil, nil)
		requireStatus(t, rep, http.StatusOK)
		require.JSONEq(t, `{"count":0}`, string(readBody(t, rep)), "expected no objects in the lagoon collection")
	})

	t.Run("NotFound", func(t *testing.T) {
		id := created.ObjectID.String()
		for _, db := range []string{"kelp", "honu", "HONU"} {
			paths := []string{
				"/v1/db/" + db + "/clct",
				"/v1/db/" + db + "/clct/ducks",
				"/v1/db/" + db + "/clct/ducks/count",
				"/v1/db/" + db + "/clct/ducks/obj",
				"/v1/db/" + db + "/clct/ducks/obj/" + id,
				"/v1/db/" + db + "/clct/ducks/obj/" + id + "/meta",
				"/v1/db/" + db + "/clct/ducks/obj/" + id + "/ver",
				"/v1/db/" + db + "/clct/ducks/obj/" + id + "/ver/8.1",
				"/v1/db/" + db + "/clct/ducks/idx",
				"/v1/db/" + db + "/clct/ducks/idx/tag",
				"/v1/db/" + db + "/clct/ducks/idx/tag/obj",
			}
			for _, path := range paths {
				requireError(t, doRequest(t, srv, http.MethodGet, path, nil, nil), errors.ErrDatabaseNotFound)
			}

			// A write to a missing database is not found before its body is read.
			requireError(t, doRequest(t, srv, http.MethodPost, "/v1/db/"+db+"/clct", []byte(`{"name":"ducks"}`), jsonDoc), errors.ErrDatabaseNotFound)
		}
	})

	t.Run("Dropped", func(t *testing.T) {
		require.NoError(t, srv.dbs.Drop("lagoon"), "could not drop the lagoon database")
		requireError(t, doRequest(t, srv, http.MethodGet, "/v1/db/lagoon/clct", nil, nil), errors.ErrDatabaseNotFound)
		requireStatus(t, doRequest(t, srv, http.MethodGet, "/v1/db/reef/clct/ducks", nil, nil), http.StatusOK)
	})
}
