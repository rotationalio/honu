package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// Exercises the five index routes (List, Create, Retrieve, Update, and Delete) and the
// reindex routes in every content type that the collection routes support. The steps
// run in order against one server per content type, because each step depends on the
// state that the steps before it leave behind.
func TestIndexes(t *testing.T) {
	for _, codec := range codecs {
		t.Run(codec.name, func(t *testing.T) {
			srv, _ := newServer(t)
			serve(t, srv)
			c := &collectionsClient{srv: srv, codec: codec}

			turtles := &metadata.Collection{Name: "turtles"}
			require.NoError(t, srv.db.New(turtles), "could not create the turtles collection")

			// Objects that the created index must be backfilled with; b has no tag.
			a, b := ulid.MakeSecure(), ulid.MakeSecure()
			createDocument(t, srv, "turtles", a, `{"tag": "leatherback", "length": 180}`)
			createDocument(t, srv, "turtles", b, `{"length": 95}`)

			base := "/v1/collections/turtles/indexes"
			tagID := store.IndexID(turtles.ID, "tag")
			tagField := &metadata.Field{Name: "tag", Type: metadata.StringField}
			tag := &metadata.Index{ID: tagID, Name: "tag", Type: metadata.UNIQUE, Field: tagField}

			t.Run("ListEmpty", func(t *testing.T) {
				rep := c.do(t, http.MethodGet, base, nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Empty(t, decodeIndexes(t, codec, rep.Body), "expected a collection without indexes to list none")
			})

			t.Run("Create", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, base, &metadata.Index{Name: "tag", Type: metadata.UNIQUE, Field: tagField})
				c.requireStatus(t, rep, http.StatusCreated)

				created := &metadata.Index{}
				codec.decode(t, rep.Body, created)
				require.Equal(t, tag, created, "expected the created index with the ID derived from the collection ID and its name")
				require.Equal(t, []ulid.ULID{a}, lookupIndex(t, srv, turtles.ID, "tag", "leatherback"), "expected the index to be backfilled with the existing objects")
			})

			t.Run("Retrieve", func(t *testing.T) {
				for _, path := range []string{base + "/tag", base + "/" + tagID.String(), "/v1/collections/" + turtles.ID.String() + "/indexes/tag"} {
					rep := c.do(t, http.MethodGet, path, nil)
					c.requireStatus(t, rep, http.StatusOK)

					retrieved := &metadata.Index{}
					codec.decode(t, rep.Body, retrieved)
					require.Equal(t, tag, retrieved, "expected %s to retrieve the created index", path)
				}
			})

			t.Run("Update", func(t *testing.T) {
				// An update that changes nothing, by name and by ID, replies with the
				// stored index.
				for _, path := range []string{base + "/tag", base + "/" + tagID.String()} {
					for _, body := range []*metadata.Index{{}, {ID: tagID, Name: "tag", Type: metadata.UNIQUE, Field: tagField}} {
						rep := c.do(t, http.MethodPut, path, body)
						c.requireStatus(t, rep, http.StatusOK)

						updated := &metadata.Index{}
						codec.decode(t, rep.Body, updated)
						require.Equal(t, tag, updated, "expected %s to reply with the stored index", path)
					}
				}
			})

			t.Run("List", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, base, &metadata.Index{Name: "length", Type: metadata.INDEX, Field: &metadata.Field{Name: "length", Type: metadata.IntField}})
				c.requireStatus(t, rep, http.StatusCreated)

				rep = c.do(t, http.MethodGet, base, nil)
				c.requireStatus(t, rep, http.StatusOK)

				names := make([]string, 0, 2)
				for _, idx := range decodeIndexes(t, codec, rep.Body) {
					names = append(names, idx.Name)
				}
				require.Equal(t, []string{"tag", "length"}, names, "expected both indexes to be listed in the order they were created")
			})

			t.Run("Reindex", func(t *testing.T) {
				// Reindex one index by name, then every index, after emptying them.
				for _, path := range []string{base + "/tag/reindex", base + "/reindex"} {
					emptyIndex(t, srv, turtles.ID, tagID)
					require.Empty(t, lookupIndex(t, srv, turtles.ID, "tag", "leatherback"), "expected an emptied index to answer no lookups")

					rep := c.do(t, http.MethodPost, path, nil)
					require.Equal(t, http.StatusNoContent, rep.StatusCode, "expected %s to reply with no content", path)
					require.Equal(t, []ulid.ULID{a}, lookupIndex(t, srv, turtles.ID, "tag", "leatherback"), "expected %s to restore the entries of the index", path)
				}

				rep := c.do(t, http.MethodPost, base+"/"+store.IndexID(turtles.ID, "length").String()+"/reindex", nil)
				require.Equal(t, http.StatusNoContent, rep.StatusCode, "expected an index to be rebuilt by ID")
				require.Equal(t, []ulid.ULID{b}, lookupIndex(t, srv, turtles.ID, "length", int64(95)), "expected the rebuilt index to answer lookups")
			})

			t.Run("Delete", func(t *testing.T) {
				rep := c.do(t, http.MethodDelete, base+"/tag", nil)
				c.requireStatus(t, rep, http.StatusNoContent)
				body, err := io.ReadAll(rep.Body)
				require.NoError(t, err, "could not read the delete response body")
				require.Empty(t, body, "expected the delete response to have no body")

				rep = c.do(t, http.MethodGet, base+"/tag", nil)
				c.requireError(t, rep, errors.ErrNoIndex)

				rep = c.do(t, http.MethodGet, base, nil)
				c.requireStatus(t, rep, http.StatusOK)
				listed := decodeIndexes(t, codec, rep.Body)
				require.Len(t, listed, 1, "expected the dropped index not to be listed")
				require.Equal(t, "length", listed[0].Name, "expected only the remaining index to be listed")

				// The dropped unique index no longer rejects a duplicate tag.
				createDocument(t, srv, "turtles", ulid.MakeSecure(), `{"tag": "leatherback"}`)
			})

			t.Run("UniqueViolation", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, base, &metadata.Index{Name: "tag", Type: metadata.UNIQUE, Field: tagField})
				require.Equal(t, http.StatusConflict, rep.StatusCode, "expected a unique violation in the backfill to be a conflict")

				reply := &api.Reply{}
				codec.decode(t, rep.Body, reply)
				require.Contains(t, reply.Error, `index "tag"`, "expected the error reply to name the index")

				rep = c.do(t, http.MethodGet, base+"/tag", nil)
				c.requireError(t, rep, errors.ErrNoIndex)
			})

			t.Run("Errors", func(t *testing.T) {
				length := &metadata.Field{Name: "length", Type: metadata.IntField}
				lengthID := store.IndexID(turtles.ID, "length").String()

				tests := []struct {
					name   string
					method string
					path   string
					body   *metadata.Index
					err    error
				}{
					{"list unknown collection", http.MethodGet, "/v1/collections/tortoises/indexes", nil, errors.ErrNoCollection},
					{"create with ID", http.MethodPost, base, &metadata.Index{ID: ulid.MakeSecure(), Name: "size", Type: metadata.INDEX, Field: length}, errors.ErrCreateID},
					{"create duplicate", http.MethodPost, base, &metadata.Index{Name: "length", Type: metadata.INDEX, Field: length}, errors.ValidationError(nil, errors.InvalidField("name", errors.ErrDuplicateIndex))},
					{"create invalid fields", http.MethodPost, base, &metadata.Index{Name: "by size", Type: metadata.BLOOM}, errors.ValidationError(nil,
						errors.InvalidField("name", errors.Fmt("%w: invalid character ' ' at position 2", errors.ErrNameChar)),
						errors.InvalidField("type", errors.ErrIndexType),
						errors.InvalidField("field", errors.ErrIndexField),
					)},
					{"create unknown collection", http.MethodPost, "/v1/collections/tortoises/indexes", &metadata.Index{Name: "size", Type: metadata.INDEX, Field: length}, errors.ErrNoCollection},
					{"retrieve unknown name", http.MethodGet, base + "/species", nil, errors.ErrNoIndex},
					{"retrieve unknown ID", http.MethodGet, base + "/" + ulid.MakeSecure().String(), nil, errors.ErrNoIndex},
					{"rename", http.MethodPut, base + "/length", &metadata.Index{Name: "size"}, errors.ValidationError(nil, errors.InvalidField("name", errors.ErrIndexImmutable))},
					{"change type and field", http.MethodPut, base + "/length", &metadata.Index{Type: metadata.UNIQUE, Field: tagField}, errors.ValidationError(nil,
						errors.InvalidField("type", errors.ErrIndexImmutable),
						errors.InvalidField("field", errors.ErrIndexImmutable),
					)},
					{"update ID mismatch", http.MethodPut, base + "/" + lengthID, &metadata.Index{ID: tagID}, errors.ErrIDMismatch},
					{"update unknown", http.MethodPut, base + "/species", &metadata.Index{}, errors.ErrNoIndex},
					{"delete unknown", http.MethodDelete, base + "/species", nil, errors.ErrNoIndex},
					{"reindex unknown", http.MethodPost, base + "/species/reindex", nil, errors.ErrNoIndex},
					{"reindex unknown collection", http.MethodPost, "/v1/collections/tortoises/indexes/reindex", nil, errors.ErrNoCollection},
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
		})
	}
}

//===========================================================================
// Index Helpers
//===========================================================================

// Decodes a list of indexes in the codec's content type: a JSON array, or a stream of
// lani frames.
func decodeIndexes(t *testing.T, codec codec, body io.Reader) (out []*metadata.Index) {
	t.Helper()
	if codec.contentType == mime.JSON {
		data, err := io.ReadAll(body)
		require.NoError(t, err, "could not read the response body")
		require.NotEqual(t, "null", string(bytes.TrimSpace(data)), "expected a list to be a JSON array, not null")
		require.NoError(t, json.Unmarshal(data, &out), "expected the response body to be a JSON array")
		return out
	}

	reader := bufio.NewReader(body)
	for {
		idx := &metadata.Index{}
		_, err := lani.ReadFrom(reader, idx)
		if errors.Is(err, io.EOF) {
			return out
		}
		require.NoError(t, err, "expected the response body to be a stream of lani frames")
		out = append(out, idx)
	}
}

// Creates a JSON document with the object ID in the collection.
func createDocument(t *testing.T, srv *Server, collection string, id ulid.ULID, doc string) {
	t.Helper()
	header := http.Header{"Content-Type": {"application/json"}, api.HeaderObjectID: {id.String()}}
	requireStatus(t, doRequest(t, srv, http.MethodPost, "/v1/collections/"+collection+"/objects", []byte(doc), header), http.StatusCreated)
}

// Returns the IDs of the objects that the index of the collection maps the value to.
func lookupIndex(t *testing.T, srv *Server, collectionID ulid.ULID, index string, value any) (found []ulid.ULID) {
	t.Helper()
	err := srv.db.View(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = tx.Collection(collectionID); err != nil {
			return err
		}
		found, err = c.Lookup(index, value)
		return err
	})
	require.NoError(t, err, "could not look up the value in the index")
	return found
}

// Replaces the bucket of the index with an empty one, simulating lost index entries.
func emptyIndex(t *testing.T, srv *Server, collectionID, indexID ulid.ULID) {
	t.Helper()
	err := srv.db.DB().Update(func(tx *bbolt.Tx) (err error) {
		bkt := tx.Bucket(collectionID[:])
		if err = bkt.DeleteBucket(indexID[:]); err != nil {
			return err
		}
		_, err = bkt.CreateBucket(indexID[:])
		return err
	})
	require.NoError(t, err, "could not empty the index bucket")
}
