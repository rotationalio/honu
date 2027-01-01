package utils_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/utils"
)

func TestOpenSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("signature") != "sesame" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		io.WriteString(w, "from the server")
	}))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "backup.tar.gz")
	require.NoError(t, os.WriteFile(file, []byte("from a file"), 0600), "could not write the file")

	for _, tc := range []struct {
		name, location, expected string
	}{
		{"Stdin", "-", "from stdin"},
		{"File", file, "from a file"},
		{"URL", srv.URL + "/backup?signature=sesame", "from the server"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := utils.OpenSource(context.Background(), tc.location, strings.NewReader("from stdin"))
			require.NoError(t, err, "could not open the source")
			defer r.Close()

			data, err := io.ReadAll(r)
			require.NoError(t, err, "could not read the source")
			require.Equal(t, tc.expected, string(data), "expected the data of the source")
		})
	}

	t.Run("MissingFile", func(t *testing.T) {
		_, err := utils.OpenSource(context.Background(), file+".missing", nil)
		require.ErrorIs(t, err, os.ErrNotExist, "expected the file not to be found")
	})

	// Errors name the URL without the credentials in it.
	t.Run("Redacted", func(t *testing.T) {
		withUser := strings.Replace(srv.URL, "http://", "http://user:hunter2@", 1)
		_, err := utils.OpenSource(context.Background(), withUser+"/backup?signature=wrong-secret", nil)
		require.ErrorIs(t, err, utils.ErrSourceStatus, "expected the status to be an error")
		require.ErrorContains(t, err, "/backup", "expected the error to name the URL")
		require.NotContains(t, err.Error(), "wrong-secret", "expected no query in the error")
		require.NotContains(t, err.Error(), "hunter2", "expected no password in the error")

		for _, location := range []string{"http://127.0.0.1:0/backup?signature=wrong-secret", "http://[::1/backup?signature=wrong-secret"} {
			_, err = utils.OpenSource(context.Background(), location, nil)
			require.Error(t, err, "expected the request to fail")
			require.NotContains(t, err.Error(), "wrong-secret", "expected no query in the error")
		}
	})
}
