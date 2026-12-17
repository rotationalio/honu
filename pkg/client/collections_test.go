package client_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

// Creates the collection with the client, failing the test if it cannot be created.
func (s *clientSuite) createCollection(cli client.Client, name string) *metadata.Collection {
	collection, err := cli.CreateCollection(s.T().Context(), &metadata.Collection{Name: name})
	s.Require().NoError(err, "could not create the %q collection", name)
	return collection
}

// A created collection has the ID and version that the server assigned, and its name,
// which must be unique, may need to be escaped in a path.
func (s *clientSuite) TestCreateCollection() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()

		ducks := s.createCollection(cli, "ducks")
		require.Equal("ducks", ducks.Name, "expected the name of the created collection")
		require.False(ducks.ID.IsZero(), "expected the server to assign the collection ID")
		require.NotNil(ducks.Version, "expected the created collection to have a version")
		require.Equal(uint32(honutest.PID), ducks.Version.Scalar.PID, "expected the version to be stamped with the PID of the server")

		cafe := s.createCollection(cli, "café")
		require.Equal("café", cafe.Name, "expected a collection whose name must be escaped in a path")

		_, err := cli.CreateCollection(s.T().Context(), &metadata.Collection{Name: "ducks"})
		requireStatusError(s.T(), err, errors.ErrCollectionExists)
	})
}

// Every collection on the server is listed.
func (s *clientSuite) TestListCollections() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		list, err := cli.ListCollections(ctx)
		require.NoError(err, "could not list the collections of an empty server")
		require.Empty(list, "expected no collections on an empty server")

		s.createCollection(cli, "ducks")
		s.createCollection(cli, "café")

		list, err = cli.ListCollections(ctx)
		require.NoError(err, "could not list the collections")
		names := make([]string, 0, len(list))
		for _, c := range list {
			names = append(names, c.Name)
		}
		slices.Sort(names)
		require.Equal([]string{"café", "ducks"}, names, "expected the created collections")
	})
}

// A collection is retrieved by its name, including a name that must be escaped, or by
// its ID.
func (s *clientSuite) TestRetrieveCollection() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		ducks := s.createCollection(cli, "ducks")
		cafe := s.createCollection(cli, "café")

		for _, identifier := range []string{"ducks", ducks.ID.String()} {
			retrieved, err := cli.RetrieveCollection(ctx, identifier)
			require.NoError(err, "could not retrieve the collection by %q", identifier)
			require.Equal(ducks.ID, retrieved.ID, "expected the collection retrieved by %q", identifier)
			require.Equal(ducks.Version.Scalar, retrieved.Version.Scalar, "expected the version of the collection retrieved by %q", identifier)
			require.True(ducks.Version.Created.Equal(retrieved.Version.Created), "expected the creation time of the version retrieved by %q", identifier)
		}

		retrieved, err := cli.RetrieveCollection(ctx, "café")
		require.NoError(err, "could not retrieve the collection by an escaped name")
		require.Equal(cafe.ID, retrieved.ID, "expected the collection with the escaped name")

		_, err = cli.RetrieveCollection(ctx, "geese")
		requireStatusError(s.T(), err, errors.ErrNoCollection)
	})
}

// A collection is updated by its name or by its ID, and its name cannot be changed.
func (s *clientSuite) TestUpdateCollection() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		ducks := s.createCollection(cli, "ducks")
		owner := ulid.MakeSecure()

		updated, err := cli.UpdateCollection(ctx, &metadata.Collection{Name: "ducks", Owner: owner, Permissions: 6})
		require.NoError(err, "could not update the collection by name")
		require.Equal(owner, updated.Owner, "expected the owner to be updated")
		require.Equal(uint8(6), updated.Permissions, "expected the permissions to be updated")
		require.Equal(ducks.Version.Scalar.VID+1, updated.Version.Scalar.VID, "expected the update to write the next version")

		updated, err = cli.UpdateCollection(ctx, &metadata.Collection{ID: ducks.ID, Owner: owner, Permissions: 4})
		require.NoError(err, "could not update the collection by ID")
		require.Equal(uint8(4), updated.Permissions, "expected the permissions to be updated by ID")
		require.Equal("ducks", updated.Name, "expected the name to be kept")

		_, err = cli.UpdateCollection(ctx, &metadata.Collection{ID: ducks.ID, Name: "geese"})
		requireStatusError(s.T(), err, errors.ErrNameImmutable)

		_, err = cli.UpdateCollection(ctx, &metadata.Collection{Name: "geese"})
		requireStatusError(s.T(), err, errors.ErrNoCollection)
	})
}

// A collection is dropped by its name or by its ID, and is then not found.
func (s *clientSuite) TestDeleteCollection() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		s.createCollection(cli, "ducks")
		cafe := s.createCollection(cli, "café")

		require.NoError(cli.DeleteCollection(ctx, "ducks"), "could not drop the collection by name")
		_, err := cli.RetrieveCollection(ctx, "ducks")
		requireStatusError(s.T(), err, errors.ErrNoCollection)
		requireStatusError(s.T(), cli.DeleteCollection(ctx, "ducks"), errors.ErrNoCollection)

		require.NoError(cli.DeleteCollection(ctx, cafe.ID.String()), "could not drop the collection by ID")
		list, err := cli.ListCollections(ctx)
		require.NoError(err, "could not list the collections")
		require.Empty(list, "expected the dropped collections not to be listed")
	})
}

// The list of collections is received as lani frames by default, as a msgpack array
// in msgpack, and as a JSON array in JSON, rendered as the server renders it.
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
		{name: "MsgPack", format: mime.MSGPACK, accept: mime.MSGPACK, list: collections, expected: collections},
		{name: "MsgPackEmpty", format: mime.MSGPACK, accept: mime.MSGPACK, list: []*metadata.Collection{}, expected: []*metadata.Collection{}},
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

// RetrieveCollection with IfNoneMatch returns ErrNotModified and no collection when an
// entity tag matches its ETag, whether it is retrieved by name or by ID.
func (s *clientSuite) TestRetrieveCollectionIfNoneMatch() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		ducks := s.createCollection(cli, "ducks")
		version := ducks.Version.Scalar

		for _, identifier := range []string{"ducks", ducks.ID.String()} {
			collection, err := cli.RetrieveCollection(ctx, identifier, client.IfNoneMatch(version))
			require.ErrorIs(err, client.ErrNotModified, "expected the collection %q to match its ETag", identifier)
			require.Nil(collection, "expected no collection for %q", identifier)
		}

		stale := lamport.Scalar{PID: honutest.PID, VID: 99}
		collection, err := cli.RetrieveCollection(ctx, "ducks", client.IfNoneMatch(stale))
		require.NoError(err, "expected a stale entity tag to retrieve the collection")
		require.Equal(ducks.ID, collection.ID, "expected the collection retrieved with a stale entity tag")

		_, err = cli.RetrieveCollection(ctx, "geese", client.IfNoneMatch("*"))
		requireStatusError(s.T(), err, errors.ErrNoCollection)
	})
}
