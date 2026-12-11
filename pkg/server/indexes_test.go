package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
)

// The index routes are not implemented yet (sc-42040), so they reply 501 instead of an
// empty success response.
func TestIndexesNotImplemented(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/collections/ducks/indexes"},
		{http.MethodPost, "/v1/collections/ducks/indexes"},
		{http.MethodGet, "/v1/collections/ducks/indexes/name"},
		{http.MethodPut, "/v1/collections/ducks/indexes/name"},
		{http.MethodDelete, "/v1/collections/ducks/indexes/name"},
	}

	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, srv.URL()+tc.path, nil)
			require.NoError(t, err, "could not create the request")
			req.Header.Set("Accept", "application/json")

			rep, err := http.DefaultClient.Do(req)
			require.NoError(t, err, "expected the server to respond to the index request")
			defer rep.Body.Close()
			require.Equal(t, http.StatusNotImplemented, rep.StatusCode, "expected the index routes to be not implemented")

			reply := &api.Reply{}
			require.NoError(t, json.NewDecoder(rep.Body).Decode(reply), "expected a JSON error reply")
			require.Equal(t, errors.ErrNotImplemented.Reply.Error, reply.Error, "expected the not implemented error message")
		})
	}
}
