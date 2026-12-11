package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/mime"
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
		{"NotFoundJSON", http.MethodGet, "/v1/geese", "application/json", mime.JSON.ContentType(), http.StatusNotFound, errors.ErrRouteNotFound.Reply.Error, ""},
		{"NotFoundLani", http.MethodGet, "/v1/geese", "application/honu+lani", mime.HONU.ContentType(), http.StatusNotFound, errors.ErrRouteNotFound.Reply.Error, ""},
		{"NotFoundDefault", http.MethodGet, "/nope", "", mime.JSON.ContentType(), http.StatusNotFound, errors.ErrRouteNotFound.Reply.Error, ""},
		{"NotFoundNested", http.MethodGet, "/v1/collections/ducks/geese", "application/json", mime.JSON.ContentType(), http.StatusNotFound, errors.ErrRouteNotFound.Reply.Error, ""},
		{"NotAllowedJSON", http.MethodDelete, "/v1/collections", "application/json", mime.JSON.ContentType(), http.StatusMethodNotAllowed, errors.ErrMethodNotAllowed.Reply.Error, "GET, HEAD, POST"},
		{"NotAllowedLani", http.MethodDelete, "/v1/collections", "application/honu+lani", mime.HONU.ContentType(), http.StatusMethodNotAllowed, errors.ErrMethodNotAllowed.Reply.Error, "GET, HEAD, POST"},
		{"NotAllowedCollection", http.MethodPost, "/v1/collections/ducks", "application/json", mime.JSON.ContentType(), http.StatusMethodNotAllowed, errors.ErrMethodNotAllowed.Reply.Error, "DELETE, GET, HEAD, PUT"},
		{"NotAllowedStatus", http.MethodPost, "/v1/status", "application/json", mime.JSON.ContentType(), http.StatusMethodNotAllowed, errors.ErrMethodNotAllowed.Reply.Error, "GET, HEAD"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, srv.URL()+tc.path, nil)
			require.NoError(t, err, "could not create the request")
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}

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
	rep, err = client.Get(srv.URL() + "/v1/collections/?q=ducks")
	require.NoError(t, err, "expected the server to respond to a path with a trailing slash")
	defer rep.Body.Close()
	require.Equal(t, http.StatusMovedPermanently, rep.StatusCode, "expected a permanent redirect for a GET request")
	require.Equal(t, "/v1/collections?q=ducks", rep.Header.Get("Location"), "expected the redirect to keep the query")
}
