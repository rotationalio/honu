package server_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/mime"
)

// In maintenance mode every request, whether or not it matches a route, replies with
// the maintenance status in the content type that the client accepts, while the probes
// keep reporting health.
func TestMaintenance(t *testing.T) {
	srv, _ := newServer(t, func(conf *config.Config) { conf.Maintenance = true })
	serve(t, srv)

	tests := []struct {
		name        string
		method      string
		path        string
		accept      string
		contentType string
		decode      func(t *testing.T, body io.Reader) *api.StatusReply
	}{
		{"StatusJSON", http.MethodGet, "/v1/status", "application/json", mime.JSON.ContentType(), decodeJSONStatus},
		{"StatusLani", http.MethodGet, "/v1/status", "application/honu+lani", mime.HONU.ContentType(), decodeLaniStatus},
		{"ListCollections", http.MethodGet, "/v1/collections", "application/json", mime.JSON.ContentType(), decodeJSONStatus},
		{"CreateCollection", http.MethodPost, "/v1/collections", "application/json", mime.JSON.ContentType(), decodeJSONStatus},
		{"RetrieveCollection", http.MethodGet, "/v1/collections/ducks", "application/honu+lani", mime.HONU.ContentType(), decodeLaniStatus},
		{"UnknownRoute", http.MethodGet, "/v1/geese", "application/json", mime.JSON.ContentType(), decodeJSONStatus},
		{"WrongMethod", http.MethodDelete, "/v1/status", "application/json", mime.JSON.ContentType(), decodeJSONStatus},
		{"TrailingSlash", http.MethodGet, "/v1/status/", "application/json", mime.JSON.ContentType(), decodeJSONStatus},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, srv.URL()+tc.path, nil)
			require.NoError(t, err, "could not create the request")
			req.Header.Set("Accept", tc.accept)

			rep, err := http.DefaultClient.Do(req)
			require.NoError(t, err, "expected the server to respond in maintenance mode")
			defer rep.Body.Close()

			require.Equal(t, http.StatusServiceUnavailable, rep.StatusCode, "expected API routes to be unavailable in maintenance mode")
			require.Equal(t, tc.contentType, rep.Header.Get("Content-Type"), "expected the maintenance status in the accepted content type")

			status := tc.decode(t, rep.Body)
			require.Equal(t, "maintenance", status.Status, "expected the reply to report maintenance mode")
		})
	}

	// The maintenance middleware passes the probes through, so that kubernetes does not
	// restart a server that is in maintenance mode.
	for _, path := range []string{"/healthz", "/livez", "/readyz"} {
		t.Run(path, func(t *testing.T) {
			rep, err := http.Get(srv.URL() + path)
			require.NoError(t, err, "expected the server to respond to the probe")
			rep.Body.Close()
			require.Equal(t, http.StatusOK, rep.StatusCode, "expected the probes to report ok in maintenance mode")
		})
	}
}
