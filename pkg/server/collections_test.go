package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// Exercises the five collection routes (List, Create, Retrieve, Update, and Delete) in
// every content type that the collection routes support. The steps run in order
// against one server per content type, because each step depends on the state that
// the steps before it leave behind.
func TestCollections(t *testing.T) {
	for _, codec := range codecs {
		t.Run(codec.name, func(t *testing.T) {
			srv, _ := newServer(t)
			serve(t, srv)
			c := &collectionsClient{srv: srv, codec: codec}

			var created *metadata.Collection

			t.Run("ListEmpty", func(t *testing.T) {
				rep := c.do(t, http.MethodGet, clctPath, nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Empty(t, codec.decodeList(t, rep.Body), "expected a new server to have no collections")
			})

			t.Run("Create", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, clctPath, &metadata.Collection{Name: "ducks", Flags: 1})
				c.requireStatus(t, rep, http.StatusCreated)

				created = &metadata.Collection{}
				codec.decode(t, rep.Body, created)
				require.Equal(t, store.CollectionID("ducks"), created.ID, "expected the collection ID to be derived from its name")
				require.Equal(t, "ducks", created.Name, "expected the created collection to have the requested name")
				require.Equal(t, uint8(1), created.Flags, "expected the created collection to have the requested flags")
				require.NotNil(t, created.Version, "expected the created collection to have a version")
				require.Nil(t, created.Version.Parent, "expected the first version of the collection to have no parent")
				require.Equal(t, created.Version.Scalar.ETag(), rep.Header.Get(headerETag), "expected the ETag of the created collection")
			})

			t.Run("Retrieve", func(t *testing.T) {
				for _, path := range []string{clctPath + "/" + created.ID.String(), clctPath + "/ducks"} {
					rep := c.do(t, http.MethodGet, path, nil)
					c.requireStatus(t, rep, http.StatusOK)

					retrieved := &metadata.Collection{}
					codec.decode(t, rep.Body, retrieved)
					require.Equal(t, created.ID, retrieved.ID, "expected %s to retrieve the created collection", path)
					require.Equal(t, created.Version.Scalar, retrieved.Version.Scalar, "expected %s to retrieve the latest version", path)
					require.Equal(t, created.Version.Scalar.ETag(), rep.Header.Get(headerETag), "expected %s to reply with the ETag of the collection", path)
				}
			})

			t.Run("Update", func(t *testing.T) {
				// Update by name, then by ID, so that both forms of the route are used
				// and the second update follows the first.
				parent := created.Version.Scalar
				for i, path := range []string{clctPath + "/ducks", clctPath + "/" + created.ID.String()} {
					flags := uint8(i + 2)
					rep := c.do(t, http.MethodPut, path, &metadata.Collection{Flags: flags})
					c.requireStatus(t, rep, http.StatusOK)

					updated := &metadata.Collection{}
					codec.decode(t, rep.Body, updated)
					require.Equal(t, created.ID, updated.ID, "expected %s to update the collection", path)
					require.Equal(t, "ducks", updated.Name, "expected %s to keep the collection name", path)
					require.Equal(t, flags, updated.Flags, "expected %s to update the flags", path)
					require.Equal(t, updated.Version.Scalar.ETag(), rep.Header.Get(headerETag), "expected the ETag of the updated collection from %s", path)

					// The update is stored as a new version whose parent is the version
					// that it modified.
					require.NotNil(t, updated.Version.Parent, "expected the update by %s to have a parent version", path)
					require.Equal(t, parent, *updated.Version.Parent, "expected the update by %s to follow the previous version", path)
					require.True(t, updated.Version.Scalar.After(&parent), "expected the update by %s to be a later version", path)

					retrieved := &metadata.Collection{}
					rep = c.do(t, http.MethodGet, clctPath+"/ducks", nil)
					c.requireStatus(t, rep, http.StatusOK)
					codec.decode(t, rep.Body, retrieved)
					require.Equal(t, updated.Version.Scalar, retrieved.Version.Scalar, "expected the update by %s to be the latest version", path)
					require.Equal(t, flags, retrieved.Flags, "expected the update by %s to be stored", path)

					parent = updated.Version.Scalar
				}
				created.Version.Scalar = parent
			})

			// After the updates, the ETag of the first version is stale.
			t.Run("Conditional", func(t *testing.T) {
				etag := created.Version.Scalar.ETag()
				for _, path := range []string{clctPath + "/ducks", clctPath + "/" + created.ID.String()} {
					for _, value := range []string{etag, "W/" + etag, `"1.1", ` + etag, "*"} {
						requireNotModified(t, c.ifNoneMatch(t, http.MethodGet, path, value), etag)
					}

					// HEAD replies 304 without counting the objects.
					rep := c.ifNoneMatch(t, http.MethodHead, path, etag)
					requireNotModified(t, rep, etag)
					require.Empty(t, rep.Header.Get(api.HeaderCount), "expected a 304 reply to HEAD not to count the objects")

					rep = c.ifNoneMatch(t, http.MethodHead, path, `"1.1"`)
					require.Equal(t, http.StatusOK, rep.StatusCode, "expected a HEAD request with a stale ETag to be answered in full")
					require.Equal(t, "0", rep.Header.Get(api.HeaderCount), "expected a full reply to HEAD to count the objects")

					// A stale or malformed ETag receives the full reply.
					for _, value := range []string{`"1.1"`, "W/", etag + " x"} {
						rep = c.ifNoneMatch(t, http.MethodGet, path, value)
						c.requireStatus(t, rep, http.StatusOK)
						require.Equal(t, etag, rep.Header.Get(headerETag), "expected the full reply to carry the ETag")

						retrieved := &metadata.Collection{}
						codec.decode(t, rep.Body, retrieved)
						require.Equal(t, created.Version.Scalar, retrieved.Version.Scalar, "expected the full reply to hold the latest version")
					}
				}

				// A missing collection is 404 whatever If-None-Match says.
				c.requireError(t, c.ifNoneMatch(t, http.MethodGet, clctPath+"/swans", "*"), errors.ErrNoCollection)
			})

			t.Run("List", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, clctPath, &metadata.Collection{Name: "geese"})
				c.requireStatus(t, rep, http.StatusCreated)

				rep = c.do(t, http.MethodGet, clctPath, nil)
				c.requireStatus(t, rep, http.StatusOK)

				names := make(map[string]*metadata.Collection)
				for _, collection := range codec.decodeList(t, rep.Body) {
					names[collection.Name] = collection
				}
				require.Len(t, names, 2, "expected both collections to be listed once")
				require.Contains(t, names, "geese", "expected the new collection to be listed")
				require.Contains(t, names, "ducks", "expected the updated collection to be listed")
				require.Equal(t, created.Version.Scalar, names["ducks"].Version.Scalar, "expected the latest version of ducks to be listed")
			})

			t.Run("Delete", func(t *testing.T) {
				rep := c.do(t, http.MethodDelete, clctPath+"/ducks?operation=drop", nil)
				c.requireStatus(t, rep, http.StatusNoContent)
				body, err := io.ReadAll(rep.Body)
				require.NoError(t, err, "could not read the delete response body")
				require.Empty(t, body, "expected the delete response to have no body")

				rep = c.do(t, http.MethodGet, clctPath+"/ducks", nil)
				c.requireError(t, rep, errors.ErrNoCollection)

				rep = c.do(t, http.MethodGet, clctPath, nil)
				c.requireStatus(t, rep, http.StatusOK)
				listed := codec.decodeList(t, rep.Body)
				require.Len(t, listed, 1, "expected the dropped collection not to be listed")
				require.Equal(t, "geese", listed[0].Name, "expected only the remaining collection to be listed")

				// A dropped collection can be created again with the same name.
				rep = c.do(t, http.MethodPost, clctPath, &metadata.Collection{Name: "ducks"})
				c.requireStatus(t, rep, http.StatusCreated)
			})

			t.Run("Errors", func(t *testing.T) {
				tests := []struct {
					name   string
					method string
					path   string
					body   *metadata.Collection
					err    error
				}{
					{"create existing", http.MethodPost, clctPath, &metadata.Collection{Name: "geese"}, errors.ErrCollectionExists},
					{"create existing in another case", http.MethodPost, clctPath, &metadata.Collection{Name: "GEESE"}, errors.ErrCollectionExists},
					{"create with ID", http.MethodPost, clctPath, &metadata.Collection{ID: ulid.MakeSecure(), Name: "swans"}, errors.ErrCreateID},
					{"create invalid name", http.MethodPost, clctPath, &metadata.Collection{Name: "two words"}, errors.ValidationError(nil, errors.InvalidField("name", errors.Fmt("%w: invalid character ' ' at position 3", errors.ErrNameChar)))},
					{"create invalid fields", http.MethodPost, clctPath, &metadata.Collection{Indexes: []*metadata.Index{{Name: "tag", Type: metadata.BLOOM}}}, errors.ValidationError(nil,
						errors.InvalidField("name", errors.ErrEmptyName),
						errors.InvalidField("indexes[0].type", errors.ErrIndexType),
						errors.InvalidField("indexes[0].field", errors.ErrIndexField),
					)},
					{"retrieve unknown name", http.MethodGet, clctPath + "/swans", nil, errors.ErrNoCollection},
					{"retrieve unknown ID", http.MethodGet, clctPath + "/" + ulid.MakeSecure().String(), nil, errors.ErrNoCollection},
					{"rename by name", http.MethodPut, clctPath + "/geese", &metadata.Collection{Name: "swans"}, errors.ErrNameImmutable},
					{"rename by ID", http.MethodPut, clctPath + "/" + store.CollectionID("geese").String(), &metadata.Collection{Name: "swans"}, errors.ErrNameImmutable},
					{"update ID mismatch", http.MethodPut, clctPath + "/" + store.CollectionID("geese").String(), &metadata.Collection{ID: store.CollectionID("ducks")}, errors.ErrIDMismatch},
					{"update unknown", http.MethodPut, clctPath + "/swans", &metadata.Collection{}, errors.ErrNoCollection},
					{"drop unknown", http.MethodDelete, clctPath + "/swans?operation=drop", nil, errors.ErrNoCollection},
					{"truncate", http.MethodDelete, clctPath + "/geese?operation=truncate", nil, errors.ErrNotImplemented},
					{"delete without operation", http.MethodDelete, clctPath + "/geese", nil, errors.Status(http.StatusBadRequest, "missing operation parameter")},
					{"delete invalid operation", http.MethodDelete, clctPath + "/geese?operation=shred", nil, errors.Status(http.StatusBadRequest, "invalid operation parameter")},
				}

				for _, tc := range tests {
					t.Run(tc.name, func(t *testing.T) {
						var body any
						if tc.body != nil {
							body = tc.body
						}
						rep := c.do(t, tc.method, tc.path, body)
						c.requireError(t, rep, tc.err)
					})
				}
			})

			// Collection names are case-insensitive: the collection is found and updated by
			// its name in any case, and is always returned with its canonical name.
			t.Run("CaseInsensitive", func(t *testing.T) {
				rep := c.do(t, http.MethodGet, clctPath+"/GEESE", nil)
				c.requireStatus(t, rep, http.StatusOK)
				collection := &metadata.Collection{}
				codec.decode(t, rep.Body, collection)
				require.Equal(t, "geese", collection.Name, "expected the collection to be returned with its canonical name")

				rep = c.do(t, http.MethodPut, clctPath+"/Geese", &metadata.Collection{Name: "GEESE", Flags: 2})
				c.requireStatus(t, rep, http.StatusOK)
				updated := &metadata.Collection{}
				codec.decode(t, rep.Body, updated)
				require.Equal(t, "geese", updated.Name, "expected a name in another case not to be a rename")
				require.Equal(t, uint8(2), updated.Flags, "expected the update to be applied")
			})
		})
	}
}

//===========================================================================
// Codecs
//===========================================================================

// A codec writes request bodies and reads response bodies in one content type.
type codec struct {
	name        string
	contentType mime.MIME
	encode      func(t *testing.T, v any) []byte
	decode      func(t *testing.T, body io.Reader, v any)
	decodeList  func(t *testing.T, body io.Reader) []*metadata.Collection
}

var codecs = []codec{
	{
		name:        "JSON",
		contentType: mime.JSON,
		encode: func(t *testing.T, v any) []byte {
			t.Helper()
			data, err := json.Marshal(v)
			require.NoError(t, err, "could not encode the request body as JSON")
			return data
		},
		decode: func(t *testing.T, body io.Reader, v any) {
			t.Helper()
			require.NoError(t, json.NewDecoder(body).Decode(v), "expected the response body to be JSON")
		},
		decodeList: func(t *testing.T, body io.Reader) (out []*metadata.Collection) {
			t.Helper()
			data, err := io.ReadAll(body)
			require.NoError(t, err, "could not read the response body")
			require.NotEqual(t, "null", string(bytes.TrimSpace(data)), "expected a list to be a JSON array, not null")
			require.NoError(t, json.Unmarshal(data, &out), "expected the response body to be a JSON array")
			return out
		},
	},
	{
		name:        "Lani",
		contentType: mime.HONU,
		encode: func(t *testing.T, v any) []byte {
			t.Helper()
			encodable, ok := v.(lani.Encodable)
			require.True(t, ok, "expected the request body to be lani encodable")
			data, err := lani.Marshal(encodable)
			require.NoError(t, err, "could not encode the request body as a lani frame")
			return data
		},
		decode: func(t *testing.T, body io.Reader, v any) {
			t.Helper()
			decodable, ok := v.(lani.Decodable)
			require.True(t, ok, "expected the response value to be lani decodable")
			data, err := io.ReadAll(body)
			require.NoError(t, err, "could not read the response body")
			require.NoError(t, lani.Unmarshal(data, decodable), "expected the response body to be exactly one lani frame")
		},
		decodeList: func(t *testing.T, body io.Reader) (out []*metadata.Collection) {
			t.Helper()
			reader := bufio.NewReader(body)
			for {
				collection := &metadata.Collection{}
				_, err := lani.ReadFrom(reader, collection)
				if errors.Is(err, io.EOF) {
					return out
				}
				require.NoError(t, err, "expected the response body to be a stream of lani frames")
				out = append(out, collection)
			}
		},
	},
}

//===========================================================================
// Client Helpers
//===========================================================================

// Sends requests to the collection routes in the content type of its codec.
type collectionsClient struct {
	srv   *Server
	codec codec
}

// Sends a request whose body, if not nil, is encoded with the codec, and accepts a
// response in the codec's content type. The body is closed when the test ends.
func (c *collectionsClient) do(t *testing.T, method, path string, body any) *http.Response {
	t.Helper()
	return c.send(t, method, path, body, nil)
}

// Sends a request without a body and with the If-None-Match header, as do does.
func (c *collectionsClient) ifNoneMatch(t *testing.T, method, path, value string) *http.Response {
	t.Helper()
	return c.send(t, method, path, nil, http.Header{headerIfNoneMatch: {value}})
}

// Sends a request as do does, with the headers added to it.
func (c *collectionsClient) send(t *testing.T, method, path string, body any, header http.Header) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(c.codec.encode(t, body))
	}

	req, err := http.NewRequest(method, c.srv.URL()+path, reader)
	require.NoError(t, err, "could not create the %s %s request", method, path)
	req.Header.Set("Accept", c.codec.contentType.String())
	if body != nil {
		req.Header.Set("Content-Type", c.codec.contentType.String())
	}
	for key, values := range header {
		req.Header[key] = values
	}

	authorize(t, c.srv, req)
	rep, err := http.DefaultClient.Do(req)
	require.NoError(t, err, "expected the server to respond to %s %s", method, path)
	t.Cleanup(func() { rep.Body.Close() })
	return rep
}

// Requires the status code, and that a response with a body is in the codec's content
// type. If the status code does not match, the error reply is included in the message.
func (c *collectionsClient) requireStatus(t *testing.T, rep *http.Response, code int) {
	t.Helper()
	if rep.StatusCode != code && rep.StatusCode >= 400 {
		reply := &api.Reply{}
		c.codec.decode(t, rep.Body, reply)
		require.Equal(t, code, rep.StatusCode, "unexpected status code with error %q", reply.Error)
	}

	require.Equal(t, code, rep.StatusCode, "unexpected status code")
	if code != http.StatusNoContent {
		require.Equal(t, c.codec.contentType.ContentType(), rep.Header.Get("Content-Type"), "expected the response in the accepted content type")
	}
}

// Requires a 304 reply with the ETag and no body.
func requireNotModified(t *testing.T, rep *http.Response, etag string) {
	t.Helper()
	require.Equal(t, http.StatusNotModified, rep.StatusCode, "expected 304 Not Modified when If-None-Match matches the ETag")
	require.Equal(t, etag, rep.Header.Get(headerETag), "expected the 304 reply to carry the ETag")

	body, err := io.ReadAll(rep.Body)
	require.NoError(t, err, "could not read the 304 reply body")
	require.Empty(t, body, "expected the 304 reply to have no body")
}

// Requires that the response is the error reply for err, in the codec's content type.
func (c *collectionsClient) requireError(t *testing.T, rep *http.Response, err error) {
	t.Helper()
	expected := &errors.StatusError{}
	require.True(t, errors.As(err, &expected), "expected %v to be a status error", err)
	require.Equal(t, expected.Code, rep.StatusCode, "expected the status code of %v", err)
	require.Equal(t, c.codec.contentType.ContentType(), rep.Header.Get("Content-Type"), "expected the error reply in the accepted content type")

	reply := &api.Reply{}
	c.codec.decode(t, rep.Body, reply)
	require.False(t, reply.Success, "expected the error reply not to be successful")
	require.Contains(t, reply.Error, expected.Message, "expected the error reply to describe %v", err)
	require.Equal(t, render.Reply(expected).ErrorDetail, reply.ErrorDetail, "expected the invalid fields of %v in the error details", err)
}

// Creates collections from the JSON requests that a replica rejected with 500 errors
// (sc-42114), written as a client other than Go writes them.
func TestCreateCollectionJSON(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)
	header := http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json"}}

	// Regression: the encryption algorithms were parsed as compression algorithms.
	t.Run("Encryption", func(t *testing.T) {
		body := `{"name": "ducks", "encryption": {"encryption_algorithm": "AES256_GCM", "sealing_algorithm": "RSA_OAEP_SHA512", "signature_algorithm": "HMAC_SHA256"}}`
		rep := doRequest(t, srv, http.MethodPost, clctPath, []byte(body), header)
		requireStatus(t, rep, http.StatusCreated)

		created := &metadata.Collection{}
		require.NoError(t, json.Unmarshal(readBody(t, rep), created), "could not decode the created collection")
		require.Equal(t, &metadata.Encryption{EncryptionAlgorithm: metadata.AES256_GCM, SealingAlgorithm: metadata.RSA_OAEP_SHA512, SignatureAlgorithm: metadata.HMAC_SHA256}, created.Encryption, "expected the encryption of the request")
	})

	// Regression: every new index kept the zero ID, so the bucket of the second index
	// clashed with the bucket of the first.
	t.Run("TwoIndexes", func(t *testing.T) {
		body := `{"name": "geese", "indexes": [
			{"name": "email", "type": "UNIQUE", "field": {"name": "email", "type": "STRING"}},
			{"name": "breed", "type": "INDEX", "field": {"name": "breed", "type": "STRING"}}
		]}`
		rep := doRequest(t, srv, http.MethodPost, clctPath, []byte(body), header)
		requireStatus(t, rep, http.StatusCreated)

		created := &metadata.Collection{}
		require.NoError(t, json.Unmarshal(readBody(t, rep), created), "could not decode the created collection")
		require.Len(t, created.Indexes, 2, "expected both indexes of the request")
		for _, idx := range created.Indexes {
			require.Equal(t, store.IndexID(created.ID, idx.Name), idx.ID, "expected index %q to have the ID derived from its name", idx.Name)
		}

		// Each index has its own bucket, so each one answers queries.
		objects := clctPath + "/geese/obj"
		doc := []byte(`{"email": "goose@example.com", "breed": "toulouse"}`)
		requireStatus(t, doRequest(t, srv, http.MethodPost, objects, doc, http.Header{"Content-Type": {"application/json"}}), http.StatusCreated)
		for _, query := range []string{"email/obj?value=goose@example.com", "breed/obj?value=toulouse"} {
			rep := doRequest(t, srv, http.MethodGet, clctPath+"/geese/idx/"+query, nil, header)
			requireStatus(t, rep, http.StatusOK)
			require.Contains(t, string(readBody(t, rep)), `"count":1`, "expected the index of %s to hold the object", query)
		}
	})

	// A value that the type of a field rejects is a bad request rather than an internal
	// error.
	t.Run("InvalidValues", func(t *testing.T) {
		tests := []struct {
			name string
			body string
		}{
			{"encryption algorithm", `{"name": "swans", "encryption": {"encryption_algorithm": "ROT13"}}`},
			{"misplaced algorithm", `{"name": "swans", "encryption": {"encryption_algorithm": "AES256_GCM", "signature_algorithm": "HPKE_X25519"}}`},
			{"compression algorithm", `{"name": "swans", "compression": {"algorithm": "ZIP"}}`},
			{"compression level", `{"name": "swans", "compression": {"algorithm": "ZSTD", "level": 23}}`},
			{"index type", `{"name": "swans", "indexes": [{"name": "tag", "type": "HASH", "field": {"name": "tag", "type": "STRING"}}]}`},
			{"field type", `{"name": "swans", "indexes": [{"name": "tag", "type": "INDEX", "field": {"name": "tag", "type": "TEXT"}}]}`},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				rep := doRequest(t, srv, http.MethodPost, clctPath, []byte(tc.body), header)
				require.Equal(t, http.StatusBadRequest, rep.StatusCode, "expected an invalid %s to be a bad request", tc.name)
			})
		}
	})
}
