package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// Exercises the four database routes (List, Create, Retrieve, and Drop) in every
// content type that they support. The steps run in order against one server per
// content type, because each step depends on the state that the steps before it leave
// behind. The server starts with the reef test database.
func TestDatabases(t *testing.T) {
	for _, codec := range codecs {
		t.Run(codec.name, func(t *testing.T) {
			srv, _ := newServer(t)
			serve(t, srv)
			c := &collectionsClient{srv: srv, codec: codec}

			var created *metadata.Database

			t.Run("List", func(t *testing.T) {
				rep := c.do(t, http.MethodGet, "/v1/db", nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Equal(t, []string{testDatabase}, databaseNames(decodeDatabases(t, codec, rep.Body)), "expected only the test database, without the system database")
			})

			t.Run("Create", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, "/v1/db", &metadata.Database{Name: "Lagoon", Flags: 1})
				c.requireStatus(t, rep, http.StatusCreated)

				created = &metadata.Database{}
				codec.decode(t, rep.Body, created)
				require.Equal(t, store.DatabaseID("lagoon"), created.ID, "expected the database ID to be derived from its canonical name")
				require.Equal(t, "lagoon", created.Name, "expected the database to be stored with its canonical name")
				require.Equal(t, uint8(1), created.Flags, "expected the created database to have the requested flags")
				require.NotNil(t, created.Version, "expected the created database to have a version")
				require.Equal(t, created.Version.Scalar.ETag(), rep.Header.Get(headerETag), "expected the ETag of the created database")
				require.False(t, created.Created.IsZero(), "expected the creation time of the database")
			})

			t.Run("Retrieve", func(t *testing.T) {
				for _, name := range []string{"lagoon", "LAGOON"} {
					rep := c.do(t, http.MethodGet, "/v1/db/"+name, nil)
					c.requireStatus(t, rep, http.StatusOK)
					require.Equal(t, created.Version.Scalar.ETag(), rep.Header.Get(headerETag), "expected the ETag of the database")

					retrieved := &metadata.Database{}
					codec.decode(t, rep.Body, retrieved)
					require.Equal(t, created.ID, retrieved.ID, "expected the database to be retrieved by %q", name)
					require.Equal(t, created.Name, retrieved.Name, "expected the database to be retrieved by %q", name)
				}

				rep := c.do(t, http.MethodGet, "/v1/db", nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.ElementsMatch(t, []string{testDatabase, "lagoon"}, databaseNames(decodeDatabases(t, codec, rep.Body)), "expected the created database to be listed")
			})

			t.Run("Conditional", func(t *testing.T) {
				etag := created.Version.Scalar.ETag()
				for _, value := range []string{etag, "W/" + etag, `"1.1", ` + etag, "*"} {
					requireNotModified(t, c.ifNoneMatch(t, http.MethodGet, "/v1/db/lagoon", value), etag)
					requireNotModified(t, c.ifNoneMatch(t, http.MethodHead, "/v1/db/LAGOON", value), etag)
				}

				// A stale or malformed ETag receives the full reply.
				for _, value := range []string{`"1.1"`, "8.12", etag + " x"} {
					rep := c.ifNoneMatch(t, http.MethodGet, "/v1/db/lagoon", value)
					c.requireStatus(t, rep, http.StatusOK)
					require.Equal(t, etag, rep.Header.Get(headerETag), "expected the full reply to carry the ETag")

					retrieved := &metadata.Database{}
					codec.decode(t, rep.Body, retrieved)
					require.Equal(t, created.ID, retrieved.ID, "expected the full reply to hold the database")
				}

				// A missing database, or the system database, is 404 whatever
				// If-None-Match says.
				c.requireError(t, c.ifNoneMatch(t, http.MethodGet, "/v1/db/kelp", "*"), errors.ErrDatabaseNotFound)
				c.requireError(t, c.ifNoneMatch(t, http.MethodGet, "/v1/db/honu", "*"), errors.ErrDatabaseNotFound)
			})

			// Two databases can have a collection with the same name, which stay apart.
			t.Run("SameCollection", func(t *testing.T) {
				for _, db := range []string{testDatabase, "lagoon"} {
					rep := c.do(t, http.MethodPost, "/v1/db/"+db+"/clct", &metadata.Collection{Name: "ducks", Flags: 2})
					c.requireStatus(t, rep, http.StatusCreated)
				}

				rep := c.do(t, http.MethodDelete, "/v1/db/lagoon/clct/ducks?operation=drop", nil)
				c.requireStatus(t, rep, http.StatusNoContent)

				rep = c.do(t, http.MethodGet, clctPath+"/ducks", nil)
				c.requireStatus(t, rep, http.StatusOK)
			})

			t.Run("Errors", func(t *testing.T) {
				tests := []struct {
					name   string
					method string
					path   string
					body   any
					err    error
				}{
					{"create existing", http.MethodPost, "/v1/db", &metadata.Database{Name: "lagoon"}, errors.ErrDatabaseExists},
					{"create existing in another case", http.MethodPost, "/v1/db", &metadata.Database{Name: "LAGOON"}, errors.ErrDatabaseExists},
					{"create system", http.MethodPost, "/v1/db", &metadata.Database{Name: "honu"}, errors.ValidationError(nil, errors.InvalidField("name", errors.ErrReservedName))},
					{"create system in another case", http.MethodPost, "/v1/db", &metadata.Database{Name: "HONU"}, errors.ValidationError(nil, errors.InvalidField("name", errors.ErrReservedName))},
					{"create invalid name", http.MethodPost, "/v1/db", &metadata.Database{Name: "two words"}, errors.ValidationError(nil, errors.InvalidField("name", errors.Fmt("%w: invalid character ' ' at position 3", errors.ErrNameChar)))},
					{"create without name", http.MethodPost, "/v1/db", &metadata.Database{}, errors.ValidationError(nil, errors.InvalidField("name", errors.ErrEmptyName))},
					{"create with ID", http.MethodPost, "/v1/db", &metadata.Database{ID: ulid.MakeSecure(), Name: "kelp"}, errors.ErrCreateID},
					{"retrieve unknown", http.MethodGet, "/v1/db/kelp", nil, errors.ErrDatabaseNotFound},
					{"retrieve system", http.MethodGet, "/v1/db/honu", nil, errors.ErrDatabaseNotFound},
					{"retrieve system in another case", http.MethodGet, "/v1/db/Honu", nil, errors.ErrDatabaseNotFound},
					{"drop unknown", http.MethodDelete, "/v1/db/kelp", nil, errors.ErrDatabaseNotFound},
					{"drop system", http.MethodDelete, "/v1/db/honu", nil, errors.ErrDatabaseNotFound},
					{"drop system in another case", http.MethodDelete, "/v1/db/HONU", nil, errors.ErrDatabaseNotFound},
				}

				for _, tc := range tests {
					t.Run(tc.name, func(t *testing.T) {
						c.requireError(t, c.do(t, tc.method, tc.path, tc.body), tc.err)
					})
				}
			})

			t.Run("Drop", func(t *testing.T) {
				rep := c.do(t, http.MethodDelete, "/v1/db/Lagoon", nil)
				require.Equal(t, http.StatusNoContent, rep.StatusCode, "expected the database to be dropped")

				c.requireError(t, c.do(t, http.MethodGet, "/v1/db/lagoon", nil), errors.ErrDatabaseNotFound)
				c.requireError(t, c.do(t, http.MethodGet, "/v1/db/lagoon/clct", nil), errors.ErrDatabaseNotFound)
				c.requireError(t, c.do(t, http.MethodDelete, "/v1/db/lagoon", nil), errors.ErrDatabaseNotFound)

				rep = c.do(t, http.MethodGet, "/v1/db", nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Equal(t, []string{testDatabase}, databaseNames(decodeDatabases(t, codec, rep.Body)), "expected the dropped database not to be listed")

				// Dropping one database leaves the collection of the same name in another.
				rep = c.do(t, http.MethodGet, clctPath+"/ducks", nil)
				c.requireStatus(t, rep, http.StatusOK)
			})

			t.Run("Recreate", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, "/v1/db", &metadata.Database{Name: "lagoon"})
				c.requireStatus(t, rep, http.StatusCreated)

				recreated := &metadata.Database{}
				codec.decode(t, rep.Body, recreated)
				require.Equal(t, created.ID, recreated.ID, "expected the recreated database to have the same ID")
				require.NotNil(t, recreated.Version.Parent, "expected the recreated database to follow the tombstone of the dropped one")

				rep = c.do(t, http.MethodGet, "/v1/db/lagoon/clct", nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Empty(t, codec.decodeList(t, rep.Body), "expected the recreated database to start with no collections")
			})
		})
	}
}

// An empty list of databases is an empty JSON array rather than null.
func TestListDatabasesEmpty(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)
	require.NoError(t, srv.dbs.Drop(testDatabase), "could not drop the test database")

	rep := doRequest(t, srv, http.MethodGet, "/v1/db", nil, http.Header{"Accept": {"application/json"}})
	requireStatus(t, rep, http.StatusOK)
	require.Equal(t, "[]", string(bytes.TrimSpace(readBody(t, rep))), "expected an empty JSON array")
}

// A read-only replica lists and retrieves databases but does not create or drop them.
func TestDatabasesReadOnly(t *testing.T) {
	srv, conf := newServer(t)
	ctx := t.Context()
	require.NoError(t, srv.Shutdown(ctx), "could not shut down the writable server")

	conf.Store.ReadOnly = true
	srv, err := New(&conf)
	require.NoError(t, err, "could not create the read-only server")
	t.Cleanup(func() { srv.Shutdown(ctx) })
	serve(t, srv)

	jsonDoc := http.Header{"Content-Type": {"application/json"}}
	requireStatus(t, doRequest(t, srv, http.MethodGet, "/v1/db", nil, nil), http.StatusOK)
	requireStatus(t, doRequest(t, srv, http.MethodGet, "/v1/db/"+testDatabase, nil, nil), http.StatusOK)
	requireError(t, doRequest(t, srv, http.MethodPost, "/v1/db", []byte(`{"name":"lagoon"}`), jsonDoc), errors.ErrReadOnlyDB)
	requireError(t, doRequest(t, srv, http.MethodDelete, "/v1/db/"+testDatabase, nil, nil), errors.ErrReadOnlyDB)
}

// Decodes a list of databases in the content type of the codec.
func decodeDatabases(t *testing.T, c codec, body io.Reader) (out []*metadata.Database) {
	t.Helper()
	switch c.contentType {
	case mime.JSON:
		data, err := io.ReadAll(body)
		require.NoError(t, err, "could not read the response body")
		require.NoError(t, json.Unmarshal(data, &out), "expected the response body to be a JSON array")
	case mime.HONU:
		reader := bufio.NewReader(body)
		for {
			db := &metadata.Database{}
			_, err := lani.ReadFrom(reader, db)
			if errors.Is(err, io.EOF) {
				return out
			}
			require.NoError(t, err, "expected the response body to be a stream of lani frames")
			out = append(out, db)
		}
	default:
		require.Fail(t, "unsupported codec", "cannot decode a list of databases as %s", c.name)
	}
	return out
}

// Returns the names of the databases.
func databaseNames(databases []*metadata.Database) []string {
	names := make([]string, 0, len(databases))
	for _, db := range databases {
		names = append(names, db.Name)
	}
	return names
}
