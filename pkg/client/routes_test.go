package client_test

import (
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

// A call of a client method that accesses a collection, object, version, or index,
// with the method and path of the request that it sends to the replica.
type routeCall struct {
	name   string
	method string
	path   string
	call   func(client.Client) error
}

// Returns a call of every client method that accesses a database, with the paths of
// its requests in the reef database.
func routeCalls() []routeCall {
	oid := ulid.MustParse("01JZ8Y7A0000000000000000AA")
	version := lamport.Scalar{PID: 8, VID: 2}
	obj := &client.Object{Metadata: &metadata.Metadata{ObjectID: oid, MIME: "application/json"}, Data: []byte(`{}`)}
	drain := func(seq func(func(*client.Object, error) bool)) error {
		var last error
		for _, err := range seq {
			last = err
		}
		return last
	}

	const clct = "/v1/db/reef/clct"
	const objPath = clct + "/Ducks/obj/01JZ8Y7A0000000000000000AA"
	return []routeCall{
		{"ListCollections", http.MethodGet, clct, func(c client.Client) error { _, err := c.ListCollections(ctx); return err }},
		{"CreateCollection", http.MethodPost, clct, func(c client.Client) error {
			_, err := c.CreateCollection(ctx, &metadata.Collection{Name: "ducks"})
			return err
		}},
		{"RetrieveCollection", http.MethodGet, clct + "/Ducks", func(c client.Client) error { _, err := c.RetrieveCollection(ctx, "Ducks"); return err }},
		{"UpdateCollection", http.MethodPut, clct + "/ducks", func(c client.Client) error {
			_, err := c.UpdateCollection(ctx, &metadata.Collection{Name: "ducks"})
			return err
		}},
		{"DeleteCollection", http.MethodDelete, clct + "/Ducks", func(c client.Client) error { return c.DeleteCollection(ctx, "Ducks") }},
		{"ListIndexes", http.MethodGet, clct + "/Ducks/idx", func(c client.Client) error { _, err := c.ListIndexes(ctx, "Ducks"); return err }},
		{"CreateIndex", http.MethodPost, clct + "/Ducks/idx", func(c client.Client) error {
			_, err := c.CreateIndex(ctx, "Ducks", &metadata.Index{Name: "tag"})
			return err
		}},
		{"RetrieveIndex", http.MethodGet, clct + "/Ducks/idx/tag", func(c client.Client) error { _, err := c.RetrieveIndex(ctx, "Ducks", "tag"); return err }},
		{"UpdateIndex", http.MethodPut, clct + "/Ducks/idx/tag", func(c client.Client) error {
			_, err := c.UpdateIndex(ctx, "Ducks", &metadata.Index{Name: "tag"})
			return err
		}},
		{"DeleteIndex", http.MethodDelete, clct + "/Ducks/idx/tag", func(c client.Client) error { return c.DeleteIndex(ctx, "Ducks", "tag") }},
		{"ReindexAll", http.MethodPost, clct + "/Ducks/idx/reindex", func(c client.Client) error { return c.Reindex(ctx, "Ducks", "") }},
		{"Reindex", http.MethodPost, clct + "/Ducks/idx/tag/reindex", func(c client.Client) error { return c.Reindex(ctx, "Ducks", "tag") }},
		{"QueryIndex", http.MethodGet, clct + "/Ducks/idx/tag/obj", func(c client.Client) error {
			return drain(c.QueryIndex(ctx, "Ducks", "tag", &client.IndexQuery{Value: "green"}))
		}},
		{"LookupUnique", http.MethodGet, clct + "/Ducks/idx/tag/obj", func(c client.Client) error { _, err := c.LookupUnique(ctx, "Ducks", "tag", "green"); return err }},
		{"CreateObject", http.MethodPost, clct + "/Ducks/obj", func(c client.Client) error { _, err := c.CreateObject(ctx, "Ducks", obj); return err }},
		{"ObjectExists", http.MethodHead, objPath, func(c client.Client) error { _, err := c.ObjectExists(ctx, "Ducks", oid); return err }},
		{"RetrieveObject", http.MethodGet, objPath, func(c client.Client) error { _, err := c.RetrieveObject(ctx, "Ducks", oid); return err }},
		{"RetrieveMetadata", http.MethodGet, objPath + "/meta", func(c client.Client) error { _, err := c.RetrieveMetadata(ctx, "Ducks", oid); return err }},
		{"UpdateObject", http.MethodPut, objPath, func(c client.Client) error { _, err := c.UpdateObject(ctx, "Ducks", obj, nil); return err }},
		{"DeleteObject", http.MethodDelete, objPath, func(c client.Client) error { return c.DeleteObject(ctx, "Ducks", oid) }},
		{"DestroyObject", http.MethodDelete, objPath, func(c client.Client) error { return c.DestroyObject(ctx, "Ducks", oid) }},
		{"CountObjects", http.MethodGet, clct + "/Ducks/count", func(c client.Client) error { _, err := c.CountObjects(ctx, "Ducks"); return err }},
		{"ListObjects", http.MethodGet, clct + "/Ducks/obj", func(c client.Client) error { return drain(c.ListObjects(ctx, "Ducks", nil)) }},
		{"ListVersions", http.MethodGet, objPath + "/ver", func(c client.Client) error { return drain(c.ListVersions(ctx, "Ducks", oid)) }},
		{"RetrieveVersion", http.MethodGet, objPath + "/ver/8.2", func(c client.Client) error {
			_, err := c.RetrieveVersion(ctx, "Ducks", oid, version)
			return err
		}},
		{"RestoreVersion", http.MethodPost, objPath + "/ver", func(c client.Client) error {
			_, err := c.RestoreVersion(ctx, "Ducks", oid, version)
			return err
		}},
	}
}

// Every method that accesses a database sends its request to the route of the
// database named in the DSN, in its canonical form.
func TestDatabaseRoutes(t *testing.T) {
	var (
		mu       sync.Mutex
		received []string
	)
	srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		received = append(received, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusTeapot)
	}))

	u, err := url.Parse(srv.URL)
	require.NoError(t, err, "could not parse the url of the test server")

	// The DSN names the database in another case, which the client sends in lowercase.
	cli, err := client.New("honu://" + u.Host + "/REEF?tlsmode=disable")
	require.NoError(t, err, "could not create the client")

	for _, tc := range routeCalls() {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			received = nil
			mu.Unlock()

			require.Error(t, tc.call(cli), "expected the error reply of the test server")

			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, []string{tc.method + " " + tc.path}, received, "expected one request to the route of the database")
		})
	}
}

// A client whose DSN does not name a database returns ErrNoDatabase from every method
// that accesses a database, without sending a request.
func TestNoDatabase(t *testing.T) {
	srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	}))

	u, err := url.Parse(srv.URL)
	require.NoError(t, err, "could not parse the url of the test server")

	cli, err := client.New("honu://" + u.Host + "?tlsmode=disable")
	require.NoError(t, err, "expected a DSN without a database to be valid")

	for _, tc := range routeCalls() {
		t.Run(tc.name, func(t *testing.T) {
			require.ErrorIs(t, tc.call(cli), client.ErrNoDatabase, "expected the client to require a database")
		})
	}
}

// The database and peer methods send their requests to the management routes, whether or
// not the DSN of the client names a database.
func TestManagementRoutes(t *testing.T) {
	var (
		mu       sync.Mutex
		received []string
	)
	srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		received = append(received, r.Method+" "+r.URL.EscapedPath())
		mu.Unlock()
		w.WriteHeader(http.StatusTeapot)
	}))

	u, err := url.Parse(srv.URL)
	require.NoError(t, err, "could not parse the url of the test server")

	calls := []routeCall{
		{"ListDatabases", http.MethodGet, "/v1/db", func(c client.Client) error { _, err := c.ListDatabases(ctx); return err }},
		{"CreateDatabase", http.MethodPost, "/v1/db", func(c client.Client) error {
			_, err := c.CreateDatabase(ctx, &metadata.Database{Name: "lagoon"})
			return err
		}},
		{"RetrieveDatabase", http.MethodGet, "/v1/db/Lagoon", func(c client.Client) error { _, err := c.RetrieveDatabase(ctx, "Lagoon"); return err }},
		{"RetrieveDatabaseEscaped", http.MethodGet, "/v1/db/two%20words", func(c client.Client) error {
			_, err := c.RetrieveDatabase(ctx, "two words")
			return err
		}},
		{"DropDatabase", http.MethodDelete, "/v1/db/Lagoon", func(c client.Client) error { return c.DropDatabase(ctx, "Lagoon") }},
		{"ListPeers", http.MethodGet, "/v1/peers", func(c client.Client) error { _, err := c.ListPeers(ctx); return err }},
		{"CreatePeer", http.MethodPost, "/v1/peers", func(c client.Client) error {
			_, err := c.CreatePeer(ctx, &metadata.Peer{PID: 12})
			return err
		}},
		{"RetrievePeer", http.MethodGet, "/v1/peers/12", func(c client.Client) error { _, err := c.RetrievePeer(ctx, 12); return err }},
		{"UpdatePeer", http.MethodPut, "/v1/peers/12", func(c client.Client) error {
			_, err := c.UpdatePeer(ctx, &metadata.Peer{PID: 12})
			return err
		}},
		{"DeletePeer", http.MethodDelete, "/v1/peers/4294967295", func(c client.Client) error { return c.DeletePeer(ctx, 4294967295) }},
		{"ListUsers", http.MethodGet, "/v1/users", func(c client.Client) error { _, err := c.ListUsers(ctx); return err }},
		{"CreateUser", http.MethodPost, "/v1/users", func(c client.Client) error {
			_, err := c.CreateUser(ctx, &api.CreateUserRequest{Username: "ada", Password: "quiet secret"})
			return err
		}},
		{"RetrieveUser", http.MethodGet, "/v1/users/ada@example.com", func(c client.Client) error { _, err := c.RetrieveUser(ctx, "ada@example.com"); return err }},
		{"DeleteUserEscaped", http.MethodDelete, "/v1/users/a%2Fb", func(c client.Client) error { return c.DeleteUser(ctx, "a/b") }},
		{"ChangePassword", http.MethodPut, "/v1/users/ada/password", func(c client.Client) error {
			_, err := c.ChangePassword(ctx, "ada", "quiet secret")
			return err
		}},
	}

	for _, path := range []string{"", "/reef"} {
		cli, err := client.New("honu://" + u.Host + path + "?tlsmode=disable")
		require.NoError(t, err, "could not create the client")

		for _, tc := range calls {
			t.Run(tc.name+path, func(t *testing.T) {
				mu.Lock()
				received = nil
				mu.Unlock()

				require.Error(t, tc.call(cli), "expected the error reply of the test server")

				mu.Lock()
				defer mu.Unlock()
				require.Equal(t, []string{tc.method + " " + tc.path}, received, "expected one request to the management route")
			})
		}
	}
}
