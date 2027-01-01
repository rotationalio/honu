package client_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/x/region"
)

// The client downloads a backup that can be restored.
func TestBackup(t *testing.T) {
	cli := honutest.New(t).Client(t)

	tests := []struct {
		name string
		opts *client.BackupOptions
	}{
		{"Default", nil},
		{"Database", &client.BackupOptions{Database: honutest.Database}},
		{"NoHistory", &client.BackupOptions{History: api.BackupHistoryNone}},
		{"Restart", &client.BackupOptions{History: api.BackupHistoryRestart}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var archive bytes.Buffer
			n, err := cli.Backup(t.Context(), &archive, tc.opts)
			require.NoError(t, err, "could not download the backup")
			require.Equal(t, int64(archive.Len()), n, "expected the number of bytes written")

			manifest, err := store.Restore(t.Context(), &config.Config{
				PID:    1,
				Region: region.GCP_US_EAST_1B,
				Store:  config.StoreConfig{DataDir: t.TempDir()},
			}, &archive)
			require.NoError(t, err, "could not restore the backup")
			require.Len(t, manifest.Databases, 1, "expected the test database")

			if tc.opts != nil {
				require.Equal(t, tc.opts.Database, manifest.Database, "unexpected database")
				require.Equal(t, tc.opts.History == api.BackupHistoryRestart, manifest.Restarted, "unexpected restart")
			}
		})
	}

	t.Run("Errors", func(t *testing.T) {
		_, err := cli.Backup(t.Context(), io.Discard, &client.BackupOptions{Database: "missing"})
		requireStatusError(t, err, errors.ErrDatabaseNotFound)

		_, err = cli.Backup(t.Context(), io.Discard, &client.BackupOptions{History: "some"})
		serr := &errors.StatusError{}
		require.True(t, errors.As(err, &serr), "expected a status error")
		require.Equal(t, http.StatusBadRequest, serr.Code, "expected the history to be invalid")
	})

	t.Run("Aborted", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/gzip")
			io.WriteString(w, "part of a backup")
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}))
		defer srv.Close()

		// The client speaks HTTP/2 by default, which the test server does not.
		cli, err := client.New("honu://"+srv.Listener.Addr().String()+"?tlsmode=disable", client.WithHTTP1())
		require.NoError(t, err, "could not create the client")

		_, err = cli.Backup(t.Context(), io.Discard, nil)
		require.Error(t, err, "expected an aborted download to be an error")
	})
}
