package server_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server"
	"go.rtnl.ai/x/region"
)

// How long the tests wait for the server to start or to stop.
const waitTimeout = 5 * time.Second

func TestShutdown(t *testing.T) {
	srv, conf := newServer(t)
	served := serve(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx), "expected the server to shut down without error")

	requireServeReturns(t, served)
	requireStoreClosed(t, conf.Store.DataPath)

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
			requireStoreClosed(t, conf.Store.DataPath)
		})
	}
}

// Creates a server that listens on a random local port and stores its data in a
// temporary directory. The server is shut down when the test ends if it is still
// running.
func newServer(t *testing.T) (*server.Server, config.Config) {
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
			DataPath: filepath.Join(t.TempDir(), "honu-test.db"),
		},
	}

	srv, err := server.New(&conf)
	require.NoError(t, err, "could not create the server")

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
		defer cancel()
		srv.Shutdown(ctx)
	})
	return srv, conf
}

// Runs Serve in a goroutine and waits until the server reports that it is ready.
// Returns a channel that receives the result of Serve.
func serve(t *testing.T, srv *server.Server) <-chan error {
	t.Helper()
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()

	require.Eventually(t, func() bool { return srv.URL() != "" }, waitTimeout, 10*time.Millisecond, "expected the server to start serving")

	rep, err := http.Get(srv.URL() + "/readyz")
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

// Requires that the store has been closed. bbolt locks the database file while it is
// open, so the file can only be opened again once the store has released it.
func requireStoreClosed(t *testing.T, path string) {
	t.Helper()
	db, err := bbolt.Open(path, 0600, &bbolt.Options{Timeout: time.Second})
	require.NoError(t, err, "expected the store to be closed so that its database file is unlocked")
	require.NoError(t, db.Close(), "could not close the database file after checking that it is unlocked")
}
