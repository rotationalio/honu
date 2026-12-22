package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/confire/contest"
	_ "go.rtnl.ai/honu/pkg/auth/password/passwordtest"
	"go.rtnl.ai/honu/pkg/auth/token"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/x/region"
)

// How long the tests wait for the server to start or to stop.
const waitTimeout = 5 * time.Second

// Regression: honudb serve panicked on the first collection create, because the
// process ID and region it stamps on versions were never set. The server is started
// from environment config, as honudb serve starts it, and creates a collection over
// HTTP; the collection must be stamped with the PID and region from the environment.
func TestServeFromEnvironment(t *testing.T) {
	dataDir := t.TempDir()

	// Every setting that affects the test is set, so that honu settings in the
	// developer's environment cannot change the result.
	t.Cleanup(contest.Env{
		"HONU_PID":                 "24",
		"HONU_REGION":              "gcp-us-east-1b",
		"HONU_MAINTENANCE":         "false",
		"HONU_BIND_ADDR":           "127.0.0.1:0",
		"HONU_LOG_LEVEL":           "error",
		"HONU_STORE_READONLY":      "false",
		"HONU_DATA_DIR":            dataDir,
		"HONU_AUTH_ADMIN_USERNAME": "admin",
		"HONU_AUTH_ADMIN_PASSWORD": "flies berries france brilliant flock broke",
	}.Set())

	srv, err := New(nil)
	require.NoError(t, err, "could not create the server from environment config")
	require.NoError(t, srv.dbs.Create(&metadata.Database{Name: testDatabase}), "could not create the test database")

	// The test uses its own client so that it can close every connection that the
	// client opened before the server shuts down (see below).
	transport := &http.Transport{}
	client := &http.Client{Transport: transport, Timeout: waitTimeout}
	served := serveWith(t, srv, client)

	// Create a collection over HTTP. A panic in the handler closes the connection, so
	// the request fails instead of returning a response.
	body, err := json.Marshal(&metadata.Collection{Name: "ducks"})
	require.NoError(t, err, "could not marshal the collection request")

	req, err := http.NewRequest(http.MethodPost, srv.URL()+clctPath, bytes.NewReader(body))
	require.NoError(t, err, "could not create the create collection request")
	req.Header.Set("Content-Type", "application/json")
	authorize(t, srv, req)

	rep, err := client.Do(req)
	require.NoError(t, err, "expected the server to respond to the create collection request")
	defer rep.Body.Close()
	require.Equal(t, http.StatusCreated, rep.StatusCode, "expected the collection to be created")

	created := &metadata.Collection{}
	require.NoError(t, json.NewDecoder(rep.Body).Decode(created), "could not decode the created collection")
	require.Equal(t, "ducks", created.Name, "expected the created collection to have the requested name")
	require.NotNil(t, created.Version, "expected the created collection to have a version")
	require.Equal(t, uint32(24), created.Version.Scalar.PID, "expected the collection to be stamped with HONU_PID")
	require.Equal(t, region.GCP_US_EAST_1B, created.Version.Region, "expected the collection to be stamped with HONU_REGION")

	// The client can dial a connection for a request and then send the request on an
	// idle connection that was freed first, leaving the dialed connection in its pool
	// without a request. Shutdown waits up to five seconds for such a connection
	// (StateNew, see net/http issue 22682), as long as the shutdown timeout, so the
	// client's idle connections are closed first.
	rep.Body.Close()
	transport.CloseIdleConnections()

	// Shut down so that the store is closed before the temporary directory is removed.
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx), "expected the server to shut down without error")
	requireServeReturns(t, served)
	requireStoreClosed(t, systemPath(dataDir))
}

func TestShutdown(t *testing.T) {
	srv, conf := newServer(t)
	served := serve(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx), "expected the server to shut down without error")

	requireServeReturns(t, served)
	requireStoreClosed(t, systemPath(conf.Store.DataDir))

	// Only the first call shuts down the server; a second call must not close the
	// store again and returns the result of the first call.
	require.NoError(t, srv.Shutdown(ctx), "expected a second shutdown to return the result of the first")
}

func TestShutdownSignal(t *testing.T) {
	// The tests in this package must not run in parallel with this test, because the
	// signal is sent to the whole test process.
	signals := []syscall.Signal{syscall.SIGINT, syscall.SIGTERM}

	for _, sig := range signals {
		t.Run(sig.String(), func(t *testing.T) {
			srv, conf := newServer(t)
			served := serve(t, srv)

			require.NoError(t, syscall.Kill(os.Getpid(), sig), "could not send %s to the test process", sig)

			requireServeReturns(t, served)
			requireStoreClosed(t, systemPath(conf.Store.DataDir))
		})
	}
}

// The database that newServer creates for the tests, and the path of its collections.
const (
	testDatabase = "reef"
	clctPath     = "/v1/db/" + testDatabase + "/clct"
)

// Creates a server that listens on a random local port and stores its data in a
// temporary directory. The server is shut down when the test ends if it is still
// running. Options modify the configuration before the server is created.
func newServer(t *testing.T, opts ...func(*config.Config)) (*Server, config.Config) {
	t.Helper()
	conf := testConfig(t, opts...)

	srv, err := New(&conf)
	require.NoError(t, err, "could not create the server")
	if !conf.Store.ReadOnly {
		require.NoError(t, srv.dbs.Create(&metadata.Database{Name: testDatabase}), "could not create the test database")
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
		defer cancel()
		srv.Shutdown(ctx)
	})
	return srv, conf
}

// Returns the configuration of a test server, which listens on a random local port and
// stores its data in a temporary directory, modified by the options.
func testConfig(t *testing.T, opts ...func(*config.Config)) config.Config {
	t.Helper()
	conf := config.Config{
		Config: logger.Config{
			LogLevel: logger.LevelDecoder(logger.LevelError),
		},
		PID:          8,
		Region:       region.DEVELOPMENT,
		BindAddr:     "127.0.0.1:0",
		ReadTimeout:  waitTimeout,
		WriteTimeout: waitTimeout,
		IdleTimeout:  waitTimeout,
		Store: config.StoreConfig{
			DataDir: t.TempDir(),
		},
		// The admin user is the user that the tests send tokens for (see bearerToken).
		Auth: config.AuthConfig{AdminUsername: "admin", AdminPassword: "theeaglefliesatmidnight"},
	}

	for _, opt := range opts {
		opt(&conf)
	}
	return conf
}

// Runs Serve in a goroutine and waits until the server reports that it is ready.
// Returns a channel that receives the result of Serve.
func serve(t *testing.T, srv *Server) <-chan error {
	t.Helper()
	return serveWith(t, srv, http.DefaultClient)
}

// Like serve, but checks that the server is ready with the client, which a server
// that uses TLS requires.
func serveWith(t *testing.T, srv *Server, client *http.Client) <-chan error {
	t.Helper()
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()

	require.Eventually(t, func() bool { return srv.URL() != "" }, waitTimeout, 10*time.Millisecond, "expected the server to start serving")

	rep, err := client.Get(srv.URL() + "/readyz")
	require.NoError(t, err, "could not check that the server is ready")
	rep.Body.Close()
	require.Equal(t, http.StatusOK, rep.StatusCode, "expected the server to be ready")
	return served
}

// Requires that Serve returns nil, which means the server shut down cleanly.
func requireServeReturns(t *testing.T, served <-chan error) {
	t.Helper()
	select {
	case err := <-served:
		require.NoError(t, err, "expected Serve to return without error after a shutdown")
	case <-time.After(waitTimeout):
		require.Fail(t, "expected Serve to return after the server shut down")
	}
}

// Returns the store of the test database of the server.
func testStore(t *testing.T, srv *Server) *store.Store {
	t.Helper()
	db, err := srv.dbs.Get(testDatabase)
	require.NoError(t, err, "could not get the store of the test database")
	return db
}

// Returns the path of the system database's file in the data directory.
func systemPath(dir string) string {
	return filepath.Join(dir, "honu", "honu.db")
}

// Requires that the store has been closed. bbolt locks the database file while it is
// open, so the file can only be opened again once the store has released it.
func requireStoreClosed(t *testing.T, path string) {
	t.Helper()
	db, err := bbolt.Open(path, 0600, &bbolt.Options{Timeout: time.Second})
	require.NoError(t, err, "expected the store to be closed so that its database file is unlocked")
	require.NoError(t, db.Close(), "could not close the database file after checking that it is unlocked")
}

// Returns a bearer token for the admin user, issued for the audience and signed with the
// signing key of the test server. Tests use it to call the routes that need a token.
func bearerToken(t *testing.T, srv *Server, audience string) string {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)

	key, err := srv.dbs.SigningKey(now)
	require.NoError(t, err, "expected the test server to have a signing key")

	compact, err := token.Sign(key, token.Claims{
		Subject:   store.AdminUserID.String(),
		Issuer:    strconv.FormatUint(uint64(srv.conf.PID), 10),
		Audience:  audience,
		IssuedAt:  now,
		NotBefore: now,
		ExpiresAt: now.Add(time.Hour),
	})
	require.NoError(t, err, "expected the test token to be signed")
	return compact
}

// Sets the bearer token of the admin user on the request. The audience is the canonical
// name of the database that the path names, or the replica for a path of the replica's
// own resources, which is the audience that the server requires for the path.
func authorize(t *testing.T, srv *Server, req *http.Request) {
	t.Helper()
	audience := metadata.SystemDatabase
	if parts := strings.Split(req.URL.Path, "/"); len(parts) > 4 && parts[1] == "v1" && parts[2] == "db" {
		audience = metadata.CanonicalName(parts[3])
	}
	req.Header.Set("Authorization", "Bearer "+bearerToken(t, srv, audience))
}
