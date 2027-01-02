package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/x/region"
)

// Exercises the peer routes in every content type that they support. The steps run in
// order against one server per content type, because each step depends on the state
// that the steps before it leave behind. The server starts with its own peer record.
func TestPeers(t *testing.T) {
	for _, codec := range codecs {
		t.Run(codec.name, func(t *testing.T) {
			srv, conf := newServer(t)
			serve(t, srv)
			c := &collectionsClient{srv: srv, codec: codec}

			var created *metadata.Peer

			t.Run("Create", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, "/v1/peers", &metadata.Peer{
					PID: 12, Name: "honu-b", Addresses: metadata.AddressList{"Honu-B"}, Region: region.LKE_US_EAST_1A,
				})
				c.requireStatus(t, rep, http.StatusCreated)

				created = &metadata.Peer{}
				codec.decode(t, rep.Body, created)
				require.EqualValues(t, 12, created.PID, "expected the PID of the request")
				require.Equal(t, metadata.AddressList{"honu-b:3264"}, created.Addresses, "expected the canonical address")
				require.NotNil(t, created.Version, "expected the replica to set the version")
				require.Equal(t, created.Version.Scalar.ETag(), rep.Header.Get(headerETag), "expected the ETag of the created peer")
				require.False(t, created.Created.IsZero(), "expected the creation time of the peer")
			})

			t.Run("List", func(t *testing.T) {
				rep := c.do(t, http.MethodGet, "/v1/peers", nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Equal(t, []uint32{conf.PID, 12}, decodePIDs(t, codec, rep.Body), "expected the local replica and the new peer in PID order")
			})

			t.Run("Retrieve", func(t *testing.T) {
				rep := c.do(t, http.MethodGet, "/v1/peers/12", nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Equal(t, created.Version.Scalar.ETag(), rep.Header.Get(headerETag), "expected the ETag of the peer")

				retrieved := &metadata.Peer{}
				codec.decode(t, rep.Body, retrieved)
				require.True(t, created.Equals(retrieved), "expected the created peer to be retrieved")

				etag := created.Version.Scalar.ETag()
				requireNotModified(t, c.ifNoneMatch(t, http.MethodGet, "/v1/peers/12", etag), etag)
				requireNotModified(t, c.ifNoneMatch(t, http.MethodHead, "/v1/peers/12", etag), etag)
			})

			t.Run("Update", func(t *testing.T) {
				// The PID is taken from the path, and fields left out are cleared.
				rep := c.do(t, http.MethodPut, "/v1/peers/12", &metadata.Peer{Addresses: metadata.AddressList{"10.0.1.5:8000"}})
				c.requireStatus(t, rep, http.StatusOK)

				updated := &metadata.Peer{}
				codec.decode(t, rep.Body, updated)
				require.EqualValues(t, 12, updated.PID, "expected the PID of the path")
				require.Empty(t, updated.Name, "expected the update to replace the record")
				require.Equal(t, metadata.AddressList{"10.0.1.5:8000"}, updated.Addresses, "expected the new address")
				require.Equal(t, updated.Version.Scalar.ETag(), rep.Header.Get(headerETag), "expected the ETag of the new version")
				require.NotEqual(t, created.Version.Scalar, updated.Version.Scalar, "expected a new version")
				require.True(t, created.Created.Equal(updated.Created), "expected the created time to be kept")
			})

			t.Run("Errors", func(t *testing.T) {
				valid := &metadata.Peer{Addresses: metadata.AddressList{"honu-c"}}
				invalid := &metadata.Peer{PID: 13, Addresses: metadata.AddressList{"http://honu"}}
				invalidAddress := errors.ValidationError(nil, errors.InvalidField("", errors.ErrInvalidAddress).SubfieldArray("addresses", 0))

				localPath := "/v1/peers/" + strconv.FormatUint(uint64(conf.PID), 10)

				tests := []struct {
					name   string
					method string
					path   string
					body   any
					err    error
				}{
					{"create the local replica", http.MethodPost, "/v1/peers", &metadata.Peer{PID: conf.PID}, errors.ErrLocalPeer},
					{"update the local replica", http.MethodPut, localPath, valid, errors.ErrLocalPeer},
					{"delete the local replica", http.MethodDelete, localPath, nil, errors.ErrLocalPeer},
					{"create existing", http.MethodPost, "/v1/peers", &metadata.Peer{PID: 12}, errors.ErrPeerExists},
					{"create without PID", http.MethodPost, "/v1/peers", valid, errors.ValidationError(nil, errors.MissingField("pid"))},
					{"create invalid address", http.MethodPost, "/v1/peers", invalid, invalidAddress},
					{"retrieve unknown", http.MethodGet, "/v1/peers/99", nil, errors.ErrPeerNotFound},
					{"retrieve zero", http.MethodGet, "/v1/peers/0", nil, errors.ErrPeerNotFound},
					{"retrieve a name", http.MethodGet, "/v1/peers/honu-b", nil, errors.ErrPeerNotFound},
					{"retrieve too large", http.MethodGet, "/v1/peers/4294967308", nil, errors.ErrPeerNotFound},
					{"update unknown", http.MethodPut, "/v1/peers/99", valid, errors.ErrPeerNotFound},
					{"update another PID", http.MethodPut, "/v1/peers/12", &metadata.Peer{PID: 13}, errors.ErrIDMismatch},
					{"update invalid address", http.MethodPut, "/v1/peers/13", invalid, invalidAddress},
					{"delete unknown", http.MethodDelete, "/v1/peers/99", nil, errors.ErrPeerNotFound},
				}

				for _, tc := range tests {
					t.Run(tc.name, func(t *testing.T) {
						c.requireError(t, c.do(t, tc.method, tc.path, tc.body), tc.err)
					})
				}
			})

			t.Run("Delete", func(t *testing.T) {
				rep := c.do(t, http.MethodDelete, "/v1/peers/12", nil)
				c.requireStatus(t, rep, http.StatusNoContent)

				c.requireError(t, c.do(t, http.MethodGet, "/v1/peers/12", nil), errors.ErrPeerNotFound)
				c.requireError(t, c.do(t, http.MethodDelete, "/v1/peers/12", nil), errors.ErrPeerNotFound)

				rep = c.do(t, http.MethodGet, "/v1/peers", nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Equal(t, []uint32{conf.PID}, decodePIDs(t, codec, rep.Body), "expected the deleted peer not to be listed")
			})
		})
	}
}

// An empty list of peers is an empty JSON array rather than null.
func TestListPeersEmpty(t *testing.T) {
	// A server that has not started has not registered itself.
	srv, _ := newServer(t)
	srv.SetStatus(true, true)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/v1/peers", nil)
	r.Header.Set("Accept", mime.JSON.ContentType())
	r.Header.Set("Authorization", "Bearer "+bearerToken(t, srv, metadata.SystemDatabase))
	srv.rootHandler().ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, "expected the peers to be listed")
	require.Equal(t, "[]", string(bytes.TrimSpace(w.Body.Bytes())), "expected an empty JSON array")
}

// A read-only replica lists and retrieves peers but does not change them.
func TestPeersReadOnly(t *testing.T) {
	srv, conf := newServer(t)
	ctx := t.Context()
	require.NoError(t, srv.dbs.System().CreatePeer(&metadata.Peer{PID: 12}), "could not create a peer")
	require.NoError(t, srv.Shutdown(ctx), "could not shut down the writable server")

	conf.Store.ReadOnly = true
	srv, err := New(&conf)
	require.NoError(t, err, "could not create the read-only server")
	t.Cleanup(func() { srv.Shutdown(ctx) })
	serve(t, srv)

	jsonDoc := http.Header{"Content-Type": {"application/json"}}
	requireStatus(t, doRequest(t, srv, http.MethodGet, "/v1/peers", nil, nil), http.StatusOK)
	requireStatus(t, doRequest(t, srv, http.MethodGet, "/v1/peers/12", nil, nil), http.StatusOK)
	requireError(t, doRequest(t, srv, http.MethodPost, "/v1/peers", []byte(`{"pid":13}`), jsonDoc), errors.ErrReadOnlyDB)
	requireError(t, doRequest(t, srv, http.MethodPut, "/v1/peers/12", []byte(`{}`), jsonDoc), errors.ErrReadOnlyDB)
	requireError(t, doRequest(t, srv, http.MethodDelete, "/v1/peers/12", nil, nil), errors.ErrReadOnlyDB)
}

// Decodes a list of peers in the content type of the codec and returns their PIDs.
func decodePIDs(t *testing.T, c codec, body io.Reader) (listed []uint32) {
	t.Helper()
	var peers []*metadata.Peer
	switch c.contentType {
	case mime.JSON:
		require.NoError(t, json.NewDecoder(body).Decode(&peers), "expected the response body to be a JSON array")
	case mime.HONU:
		reader := bufio.NewReader(body)
		for {
			peer := &metadata.Peer{}
			_, err := lani.ReadFrom(reader, peer)
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err, "expected the response body to be a stream of lani frames")
			peers = append(peers, peer)
		}
	default:
		require.Fail(t, "unsupported codec", "cannot decode a list of peers as %s", c.name)
	}

	for _, peer := range peers {
		listed = append(listed, peer.PID)
	}
	return listed
}
