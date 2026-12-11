package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/mime"
)

// The status endpoint is written in the content type that the client accepts.
func TestStatus(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)

	tests := []struct {
		name        string
		accept      string // the Accept header, empty if the header is not sent
		contentType string
		decode      func(t *testing.T, body io.Reader) *api.StatusReply
	}{
		{"JSON", "application/json", mime.JSON.ContentType(), decodeJSONStatus},
		{"MsgPack", "application/msgpack", mime.MSGPACK.ContentType(), decodeMsgPackStatus},
		{"Lani", "application/honu+lani", mime.HONU.ContentType(), decodeLaniStatus},
		{"Default", "", mime.JSON.ContentType(), decodeJSONStatus},
		{"Any", "*/*", mime.JSON.ContentType(), decodeJSONStatus},
		{"Preference", "application/honu+lani, application/json", mime.HONU.ContentType(), decodeLaniStatus},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, srv.URL()+"/v1/status", nil)
			require.NoError(t, err, "could not create the status request")
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}

			rep, err := http.DefaultClient.Do(req)
			require.NoError(t, err, "expected the server to respond to the status request")
			defer rep.Body.Close()

			require.Equal(t, http.StatusOK, rep.StatusCode, "expected the status request to succeed")
			require.Equal(t, tc.contentType, rep.Header.Get("Content-Type"), "expected the status in the accepted content type")

			status := tc.decode(t, rep.Body)
			require.Equal(t, "ok", status.Status, "expected a healthy, ready server to report ok")
			require.Equal(t, pkg.Version(false), status.Version, "expected the status to report the server version")
			require.NotEmpty(t, status.Uptime, "expected the status to report the server uptime")
		})
	}

	// A content type that the server cannot write is not acceptable.
	t.Run("NotAcceptable", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, srv.URL()+"/v1/status", nil)
		require.NoError(t, err, "could not create the status request")
		req.Header.Set("Accept", "application/xml")

		rep, err := http.DefaultClient.Do(req)
		require.NoError(t, err, "expected the server to respond to the status request")
		defer rep.Body.Close()
		require.Equal(t, http.StatusNotAcceptable, rep.StatusCode, "expected an unsupported Accept header to be not acceptable")
	})
}

// The kubernetes probes report the health and ready status of the server as text.
func TestProbes(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)

	tests := []struct {
		name    string
		healthy bool
		ready   bool
		path    string
		status  int
		body    string
	}{
		{"HealthzOK", true, true, "/healthz", http.StatusOK, "ok"},
		{"LivezOK", true, true, "/livez", http.StatusOK, "ok"},
		{"ReadyzOK", true, true, "/readyz", http.StatusOK, "ok"},
		{"HealthzNotReady", true, false, "/healthz", http.StatusOK, "ok"},
		{"ReadyzNotReady", true, false, "/readyz", http.StatusServiceUnavailable, "not ready"},
		{"HealthzUnhealthy", false, false, "/healthz", http.StatusServiceUnavailable, "unhealthy"},
		{"LivezUnhealthy", false, false, "/livez", http.StatusServiceUnavailable, "unhealthy"},
		{"ReadyzUnhealthy", false, false, "/readyz", http.StatusServiceUnavailable, "not ready"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv.SetStatus(tc.healthy, tc.ready)
			t.Cleanup(func() { srv.SetStatus(true, true) })

			rep, err := http.Get(srv.URL() + tc.path)
			require.NoError(t, err, "expected the server to respond to the probe")
			defer rep.Body.Close()

			body, err := io.ReadAll(rep.Body)
			require.NoError(t, err, "could not read the probe body")
			require.Equal(t, tc.status, rep.StatusCode, "expected the probe status code to reflect the server status")
			require.Equal(t, "text/plain; charset=utf-8", rep.Header.Get("Content-Type"), "expected the probe to reply in plain text")
			require.Equal(t, tc.body+"\n", string(body), "expected the probe body to describe the server status")
		})
	}
}

func decodeJSONStatus(t *testing.T, body io.Reader) *api.StatusReply {
	t.Helper()
	status := &api.StatusReply{}
	require.NoError(t, json.NewDecoder(body).Decode(status), "expected the status to be JSON")
	return status
}

func decodeMsgPackStatus(t *testing.T, body io.Reader) *api.StatusReply {
	t.Helper()
	status := &api.StatusReply{}
	require.NoError(t, status.DecodeMsg(msgp.NewReader(body)), "expected the status to be msgpack")
	return status
}

func decodeLaniStatus(t *testing.T, body io.Reader) *api.StatusReply {
	t.Helper()
	data, err := io.ReadAll(body)
	require.NoError(t, err, "could not read the status body")

	status := &api.StatusReply{}
	require.NoError(t, lani.Unmarshal(data, status), "expected the status to be exactly one lani frame")
	return status
}
