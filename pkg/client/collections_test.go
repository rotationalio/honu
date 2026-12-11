package client_test

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// The collection methods create, list, retrieve, update, and drop collections on a
// Honu server, in lani (the default), in msgpack (which collections do not support, so
// they fall back to JSON), and in JSON.
func TestCollections(t *testing.T) {
	for _, format := range []mime.MIME{mime.HONU, mime.MSGPACK, mime.JSON} {
		t.Run(format.String(), func(t *testing.T) {
			cli, err := client.New(startHonu(t), client.WithFormat(format))
			require.NoError(t, err, "could not create the client")
			ctx := t.Context()

			list, err := cli.ListCollections(ctx)
			require.NoError(t, err, "could not list the collections of an empty server")
			require.Empty(t, list, "expected no collections on a new server")

			// Create
			ducks, err := cli.CreateCollection(ctx, &metadata.Collection{Name: "ducks"})
			require.NoError(t, err, "could not create the ducks collection")
			require.Equal(t, "ducks", ducks.Name, "expected the name of the created collection")
			require.False(t, ducks.ID.IsZero(), "expected the server to assign the collection ID")
			require.NotNil(t, ducks.Version, "expected the created collection to have a version")
			require.Equal(t, uint32(8), ducks.Version.Scalar.PID, "expected the version to be stamped with the PID of the server")

			cafe, err := cli.CreateCollection(ctx, &metadata.Collection{Name: "café"})
			require.NoError(t, err, "could not create a collection whose name must be escaped in a path")

			_, err = cli.CreateCollection(ctx, &metadata.Collection{Name: "ducks"})
			requireStatusError(t, err, errors.ErrCollectionExists)

			// List
			list, err = cli.ListCollections(ctx)
			require.NoError(t, err, "could not list the collections")
			names := make([]string, 0, len(list))
			for _, c := range list {
				names = append(names, c.Name)
			}
			slices.Sort(names)
			require.Equal(t, []string{"café", "ducks"}, names, "expected the created collections")

			// Retrieve by name and by ID
			for _, identifier := range []string{"ducks", ducks.ID.String()} {
				retrieved, err := cli.RetrieveCollection(ctx, identifier)
				require.NoError(t, err, "could not retrieve the collection by %q", identifier)
				require.Equal(t, ducks.ID, retrieved.ID, "expected the collection retrieved by %q", identifier)
				require.Equal(t, ducks.Version.Scalar, retrieved.Version.Scalar, "expected the version of the collection retrieved by %q", identifier)
				require.True(t, ducks.Version.Created.Equal(retrieved.Version.Created), "expected the creation time of the version retrieved by %q", identifier)
			}

			retrieved, err := cli.RetrieveCollection(ctx, "café")
			require.NoError(t, err, "could not retrieve the collection by an escaped name")
			require.Equal(t, cafe.ID, retrieved.ID, "expected the collection with the escaped name")

			_, err = cli.RetrieveCollection(ctx, "geese")
			requireStatusError(t, err, errors.ErrNoCollection)

			// Update by name and by ID
			owner := ulid.MakeSecure()
			updated, err := cli.UpdateCollection(ctx, &metadata.Collection{Name: "ducks", Owner: owner, Permissions: 6})
			require.NoError(t, err, "could not update the collection by name")
			require.Equal(t, owner, updated.Owner, "expected the owner to be updated")
			require.Equal(t, uint8(6), updated.Permissions, "expected the permissions to be updated")
			require.Equal(t, ducks.Version.Scalar.VID+1, updated.Version.Scalar.VID, "expected the update to write the next version")

			updated, err = cli.UpdateCollection(ctx, &metadata.Collection{ID: ducks.ID, Owner: owner, Permissions: 4})
			require.NoError(t, err, "could not update the collection by ID")
			require.Equal(t, uint8(4), updated.Permissions, "expected the permissions to be updated by ID")
			require.Equal(t, "ducks", updated.Name, "expected the name to be kept")

			_, err = cli.UpdateCollection(ctx, &metadata.Collection{ID: ducks.ID, Name: "geese"})
			requireStatusError(t, err, errors.ErrNameImmutable)

			_, err = cli.UpdateCollection(ctx, &metadata.Collection{Name: "geese"})
			requireStatusError(t, err, errors.ErrNoCollection)

			// Delete
			require.NoError(t, cli.DeleteCollection(ctx, "ducks"), "could not drop the collection")
			_, err = cli.RetrieveCollection(ctx, "ducks")
			requireStatusError(t, err, errors.ErrNoCollection)
			requireStatusError(t, cli.DeleteCollection(ctx, "ducks"), errors.ErrNoCollection)

			require.NoError(t, cli.DeleteCollection(ctx, cafe.ID.String()), "could not drop the collection by ID")
			list, err = cli.ListCollections(ctx)
			require.NoError(t, err, "could not list the collections")
			require.Empty(t, list, "expected the dropped collections not to be listed")
		})
	}
}

// Requires that the error is the reply of the status error.
func requireStatusError(t *testing.T, err error, expected *api.StatusError) {
	t.Helper()
	serr := &api.StatusError{}
	require.True(t, errors.As(err, &serr), "expected %v to be a status error", err)
	require.Equal(t, expected.Code, serr.Code, "expected the status code of %v", expected)
	require.Equal(t, expected.Reply.Error, serr.Reply.Error, "expected the error message of %v", expected)
}

// Starts a Honu server on a random local port with its data in a temporary directory,
// and returns its DSN. The server is shut down when the test ends.
//
// TODO: replace with pkg/honutest (step 6 of sc-42036).
func startHonu(t *testing.T) string {
	t.Helper()
	conf := config.Config{
		Config:       logger.Config{LogLevel: logger.LevelDecoder(logger.LevelError)},
		PID:          8,
		Region:       region.DEVELOPMENT,
		BindAddr:     "127.0.0.1:0",
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 5 * time.Second,
		IdleTimeout:  5 * time.Second,
		Store:        config.StoreConfig{DataPath: filepath.Join(t.TempDir(), "honu.db")},
	}

	srv, err := server.New(&conf)
	require.NoError(t, err, "could not create the honu server")

	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
		<-served
	})

	require.Eventually(t, func() bool { return srv.URL() != "" }, 5*time.Second, 10*time.Millisecond, "expected the server to start")
	u, err := url.Parse(srv.URL())
	require.NoError(t, err, "could not parse the server url")
	return "honu://" + u.Host + "?tlsmode=disable"
}

// The list of collections is received as lani frames by default and as a JSON array
// otherwise, rendered as the server renders it.
func TestListCollectionsFormats(t *testing.T) {
	collections := []*metadata.Collection{
		{ID: ulid.MakeSecure(), Name: "ducks", Permissions: 6},
		{ID: ulid.MakeSecure(), Name: "geese"},
	}

	tests := []struct {
		name     string
		format   mime.MIME
		accept   mime.MIME
		list     []*metadata.Collection
		expected []*metadata.Collection
	}{
		{name: "Lani", format: mime.HONU, accept: mime.HONU, list: collections, expected: collections},
		{name: "LaniEmpty", format: mime.HONU, accept: mime.HONU, list: []*metadata.Collection{}, expected: []*metadata.Collection{}},
		{name: "MsgPack", format: mime.MSGPACK, accept: mime.JSON, list: collections, expected: collections},
		{name: "JSON", format: mime.JSON, accept: mime.JSON, list: collections, expected: collections},
		{name: "JSONEmpty", format: mime.JSON, accept: mime.JSON, list: []*metadata.Collection{}, expected: []*metadata.Collection{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Accept") != tc.accept.String() {
					http.Error(w, "unexpected accept "+r.Header.Get("Accept"), http.StatusExpectationFailed)
					return
				}
				render.Negotiate(r).Render(http.StatusOK, w, render.Frames[*metadata.Collection](tc.list))
			}))

			cli, err := client.New(dsnFor(srv, client.TLSDisable), client.WithFormat(tc.format))
			require.NoError(t, err, "could not create the client")

			list, err := cli.ListCollections(t.Context())
			require.NoError(t, err, "expected the list to be accepted as %s", tc.accept)
			require.Equal(t, tc.expected, list, "expected the list of collections")
		})
	}

	t.Run("TruncatedFrame", func(t *testing.T) {
		srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := lani.Marshal(collections[0])
			w.Header().Set("Content-Type", mime.HONU.ContentType())
			w.Write(data[:len(data)-1])
		}))

		cli, err := client.New(dsnFor(srv, client.TLSDisable))
		require.NoError(t, err, "could not create the client")

		_, err = cli.ListCollections(t.Context())
		require.Error(t, err, "expected a truncated frame to be an error rather than a shorter list")
	})
}
