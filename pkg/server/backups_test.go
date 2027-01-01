package server

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
)

// Sends an authorized request for a backup with the query.
func requestBackup(t *testing.T, srv *Server, method, query string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL()+"/v1/backup"+query, nil)
	require.NoError(t, err, "could not create the request")
	authorize(t, srv, req)

	rep, err := http.DefaultClient.Do(req)
	require.NoError(t, err, "could not send the request")
	t.Cleanup(func() { rep.Body.Close() })
	return rep
}

// Reads the archive to its end and returns its manifest.
func readBackup(t *testing.T, r io.Reader) (manifest store.BackupManifest) {
	t.Helper()
	compressed, err := gzip.NewReader(r)
	require.NoError(t, err, "expected a gzipped backup")

	archive := tar.NewReader(compressed)
	header, err := archive.Next()
	require.NoError(t, err, "expected a tar archive")
	require.Equal(t, store.BackupManifestName, header.Name, "expected the manifest first")
	require.NoError(t, json.NewDecoder(archive).Decode(&manifest), "could not decode the manifest")

	_, err = io.Copy(io.Discard, compressed)
	require.NoError(t, err, "expected a whole backup")
	return manifest
}

func TestBackupRoute(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)

	tests := []struct {
		name      string
		query     string
		database  string
		history   bool
		restarted bool
	}{
		{"Replica", "", "", true, false},
		{"Full", "?history=full", "", true, false},
		{"Database", "?db=" + testDatabase, testDatabase, true, false},
		{"NoHistory", "?history=none", "", false, false},
		{"Restart", "?history=restart", "", false, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := requestBackup(t, srv, http.MethodGet, tc.query)
			requireStatus(t, rep, http.StatusOK)
			require.Equal(t, "application/gzip", rep.Header.Get("Content-Type"), "expected a gzip reply")
			require.Contains(t, rep.Header.Get("Content-Disposition"), ".tar.gz", "expected a file name")

			manifest := readBackup(t, rep.Body)
			require.Equal(t, tc.database, manifest.Database, "unexpected database")
			require.Equal(t, tc.history, manifest.History, "unexpected history")
			require.Equal(t, tc.restarted, manifest.Restarted, "unexpected restart")
		})
	}

	t.Run("Errors", func(t *testing.T) {
		for query, status := range map[string]int{
			"?history=some": http.StatusBadRequest,
			"?db=missing":   http.StatusNotFound,
			"?db=honu":      http.StatusNotFound,
		} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				rep := requestBackup(t, srv, method, query)
				require.Equal(t, status, rep.StatusCode, "unexpected status of %s %s", method, query)
			}
		}
	})

	t.Run("Unauthenticated", func(t *testing.T) {
		rep, err := http.Get(srv.URL() + "/v1/backup")
		require.NoError(t, err, "could not send the request")
		defer rep.Body.Close()
		require.Equal(t, http.StatusUnauthorized, rep.StatusCode, "expected a token to be required")
	})

	t.Run("InProgress", func(t *testing.T) {
		running, err := srv.dbs.Backup(context.Background(), store.BackupOptions{})
		require.NoError(t, err, "could not take the backup")
		defer running.Close()

		rep := requestBackup(t, srv, http.MethodGet, "?history=none")
		require.Equal(t, http.StatusTooManyRequests, rep.StatusCode, "expected a different backup to be refused")

		rep = requestBackup(t, srv, http.MethodHead, "?history=none")
		require.Equal(t, http.StatusOK, rep.StatusCode, "expected HEAD not to take a backup")

		rep = requestBackup(t, srv, http.MethodGet, "")
		requireStatus(t, rep, http.StatusOK)
		require.Equal(t, running.Manifest.Created, readBackup(t, rep.Body).Created, "expected the backup to be shared")
	})
}

// A download that does not finish fails, rather than ending as though it were whole.
func TestBackupRouteAborted(t *testing.T) {
	// A server with more data than the connection can buffer, so that the server is
	// still writing the backup while the client has only read the start of it.
	setup := func(t *testing.T, opts ...func(*config.Config)) *Server {
		srv, _ := newServer(t, opts...)
		db := testStore(t, srv)
		require.NoError(t, db.New(&metadata.Collection{Name: "turtles"}), "could not create the collection")

		// Random documents do not compress.
		data := make([]byte, 8<<20)
		for range 4 {
			rand.Read(data)
			require.NoError(t, db.Update(func(tx *store.Tx) error {
				c, err := tx.Collection("turtles")
				if err != nil {
					return err
				}
				return c.Create(&metadata.Metadata{MIME: "application/octet-stream"}, data)
			}), "could not create the object")
		}
		return srv
	}

	// Starts a download and reads its first byte.
	start := func(t *testing.T, srv *Server) io.Reader {
		rep := requestBackup(t, srv, http.MethodGet, "")
		requireStatus(t, rep, http.StatusOK)
		_, err := rep.Body.Read(make([]byte, 1))
		require.NoError(t, err, "could not start the download")
		return rep.Body
	}

	t.Run("Shutdown", func(t *testing.T) {
		srv := setup(t)
		served := serve(t, srv)
		body := start(t, srv)

		stopped := make(chan error, 1)
		go func() { stopped <- srv.Shutdown(context.Background()) }()

		// The client reads after the backup is canceled, so the server cannot finish.
		require.Eventually(t, func() bool {
			_, err := srv.dbs.Backup(context.Background(), store.BackupOptions{Database: "missing"})
			return errors.Is(err, errors.ErrClosed)
		}, 10*time.Second, 5*time.Millisecond, "expected backups to be canceled")

		_, err := io.Copy(io.Discard, body)
		require.Error(t, err, "expected the download to fail")
		require.NoError(t, <-stopped, "expected the server to shut down")
		requireServeReturns(t, served)
	})

	t.Run("Stalled", func(t *testing.T) {
		srv := setup(t, func(conf *config.Config) {
			conf.WriteTimeout = 250 * time.Millisecond
		})
		serve(t, srv)
		body := start(t, srv)

		// A different backup can run once the stalled client is cut off.
		require.Eventually(t, func() bool {
			backup, err := srv.dbs.Backup(context.Background(), store.BackupOptions{Database: testDatabase})
			if err != nil {
				return false
			}
			backup.Close()
			return true
		}, 10*time.Second, 100*time.Millisecond, "expected the stalled download to release the backup")

		_, err := io.Copy(io.Discard, body)
		require.Error(t, err, "expected the download to fail")
	})
}
