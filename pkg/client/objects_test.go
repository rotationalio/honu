package client_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/ulid"
)

// Returns a text object with the document, and the object ID if it is not zero.
func textObject(objectID ulid.ULID, doc string) *client.Object {
	return &client.Object{
		Metadata: &metadata.Metadata{ObjectID: objectID, MIME: "text/plain"},
		Data:     []byte(doc),
	}
}

// Creates the object with the client, failing the test if it cannot be created.
func (s *clientSuite) createObject(cli client.Client, collection string, obj *client.Object) *metadata.Metadata {
	meta, err := cli.CreateObject(s.T().Context(), collection, obj)
	s.Require().NoError(err, "could not create an object in the %q collection", collection)
	return meta
}

// A created object has the object ID and version that the server assigned, or the
// object ID that the client supplied, and the MIME type, schema, and owner of the
// metadata that the client sent.
func (s *clientSuite) TestCreateObject() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		schema, err := metadata.ParseSchemaVersion("duck@1.0.0")
		require.NoError(err, "could not parse the schema")
		owner := ulid.MakeSecure()

		mallard := s.createObject(cli, "ducks", &client.Object{
			Metadata: &metadata.Metadata{MIME: "text/plain", Schema: schema, Owner: owner},
			Data:     []byte("quack"),
		})
		require.False(mallard.ObjectID.IsZero(), "expected the server to assign the object ID")
		require.NotNil(mallard.Version, "expected the created object to have a version")
		require.Equal(uint32(honutest.PID), mallard.Version.Scalar.PID, "expected the version to be stamped with the PID of the server")
		require.Equal("text/plain", mallard.MIME, "expected the MIME type to be the Content-Type of the document")
		require.Equal(schema.String(), mallard.Schema.String(), "expected the schema to be sent as a header")
		require.Equal(owner, mallard.Owner, "expected the owner to be sent as a header")

		tealID := ulid.MakeSecure()
		teal := s.createObject(cli, "ducks", textObject(tealID, "teal"))
		require.Equal(tealID, teal.ObjectID, "expected the supplied object ID to be kept")

		_, err = cli.CreateObject(ctx, "ducks", textObject(tealID, "again"))
		requireStatusError(s.T(), err, errors.ErrAlreadyExists)

		_, err = cli.CreateObject(ctx, "ducks", &client.Object{Data: []byte("no type")})
		requireStatusError(s.T(), err, errors.ErrMissingContentType)

		_, err = cli.CreateObject(ctx, "geese", textObject(ulid.Zero, "honk"))
		requireStatusError(s.T(), err, errors.ErrNoCollection)
	})
}

// ObjectExists tells a live object, a deleted or destroyed object, and an object that
// was never stored apart.
func (s *clientSuite) TestObjectExists() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		live := s.createObject(cli, "ducks", textObject(ulid.Zero, "live"))
		deleted := s.createObject(cli, "ducks", textObject(ulid.Zero, "deleted"))
		destroyed := s.createObject(cli, "ducks", textObject(ulid.Zero, "destroyed"))
		require.NoError(cli.DeleteObject(ctx, "ducks", deleted.ObjectID), "could not delete the object")
		require.NoError(cli.DestroyObject(ctx, "ducks", destroyed.ObjectID), "could not destroy the object")

		tests := []struct {
			name     string
			objectID ulid.ULID
			expected client.ObjectState
		}{
			{"Live", live.ObjectID, client.ObjectLive},
			{"Deleted", deleted.ObjectID, client.ObjectDeleted},
			{"Destroyed", destroyed.ObjectID, client.ObjectDeleted},
			{"NeverStored", ulid.MakeSecure(), client.ObjectNotFound},
		}

		for _, tc := range tests {
			state, err := cli.ObjectExists(ctx, "ducks", tc.objectID)
			require.NoError(err, "could not check that the %s object exists", tc.name)
			require.Equal(tc.expected, state, "expected the state of the %s object", tc.name)
		}

		// The reply to HEAD has no body, so a missing collection cannot be told apart.
		state, err := cli.ObjectExists(ctx, "geese", live.ObjectID)
		require.NoError(err, "could not check that an object in a missing collection exists")
		require.Equal(client.ObjectNotFound, state, "expected an object in a missing collection to be not found")
	})
}

// RetrieveObject and RetrieveMetadata return the latest version of a live object, and
// fail for an object that was deleted or never stored.
func (s *clientSuite) TestRetrieveObject() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		mallard := s.createObject(cli, "ducks", textObject(ulid.Zero, "quack"))

		obj, err := cli.RetrieveObject(ctx, "ducks", mallard.ObjectID)
		require.NoError(err, "could not retrieve the object")
		require.Equal([]byte("quack"), obj.Data, "expected the document of the object")
		require.Equal(mallard.ObjectID, obj.Metadata.ObjectID, "expected the metadata of the object")
		require.True(mallard.Version.Scalar.Equals(&obj.Metadata.Version.Scalar), "expected the latest version of the object")

		meta, err := cli.RetrieveMetadata(ctx, "ducks", mallard.ObjectID)
		require.NoError(err, "could not retrieve the metadata of the object")
		require.Equal("text/plain", meta.MIME, "expected the MIME type in the metadata")
		require.True(mallard.Version.Scalar.Equals(&meta.Version.Scalar), "expected the metadata of the latest version")

		require.NoError(cli.DeleteObject(ctx, "ducks", mallard.ObjectID), "could not delete the object")
		_, err = cli.RetrieveObject(ctx, "ducks", mallard.ObjectID)
		requireStatusError(s.T(), err, errors.ErrDeleted)
		_, err = cli.RetrieveMetadata(ctx, "ducks", mallard.ObjectID)
		requireStatusError(s.T(), err, errors.ErrDeleted)

		missing := ulid.MakeSecure()
		_, err = cli.RetrieveObject(ctx, "ducks", missing)
		requireStatusError(s.T(), err, errors.ErrNotFound)
		_, err = cli.RetrieveMetadata(ctx, "ducks", missing)
		requireStatusError(s.T(), err, errors.ErrNotFound)

		_, err = cli.RetrieveObject(ctx, "geese", missing)
		requireStatusError(s.T(), err, errors.ErrNoCollection)
	})
}

// UpdateObject writes a new version of a live object, unconditionally or at the
// expected version, and keeps the metadata fields that it does not set.
func (s *clientSuite) TestUpdateObject() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		owner := ulid.MakeSecure()
		mallard := s.createObject(cli, "ducks", &client.Object{
			Metadata: &metadata.Metadata{MIME: "text/plain", Owner: owner},
			Data:     []byte("quack"),
		})

		updated, err := cli.UpdateObject(ctx, "ducks", textObject(mallard.ObjectID, "QUACK"), &mallard.Version.Scalar)
		require.NoError(err, "could not update the object at its expected version")
		require.True(updated.Version.Scalar.After(&mallard.Version.Scalar), "expected the update to write a new version")
		require.Equal(owner, updated.Owner, "expected the owner to be kept when it is not sent")

		obj, err := cli.RetrieveObject(ctx, "ducks", mallard.ObjectID)
		require.NoError(err, "could not retrieve the updated object")
		require.Equal([]byte("QUACK"), obj.Data, "expected the document of the new version")

		_, err = cli.UpdateObject(ctx, "ducks", textObject(mallard.ObjectID, "stale"), &mallard.Version.Scalar)
		requireStatusError(s.T(), err, errors.ErrVersionConflict)

		latest, err := cli.UpdateObject(ctx, "ducks", textObject(mallard.ObjectID, "unconditional"), nil)
		require.NoError(err, "could not update the object without an expected version")
		require.True(latest.Version.Scalar.After(&updated.Version.Scalar), "expected the unconditional update to write a new version")

		_, err = cli.UpdateObject(ctx, "ducks", textObject(ulid.Zero, "no id"), nil)
		require.ErrorIs(err, client.ErrMissingObjectID, "expected an update without an object ID to be rejected by the client")

		_, err = cli.UpdateObject(ctx, "ducks", textObject(ulid.MakeSecure(), "never stored"), nil)
		requireStatusError(s.T(), err, errors.ErrNotFound)

		require.NoError(cli.DeleteObject(ctx, "ducks", mallard.ObjectID), "could not delete the object")
		_, err = cli.UpdateObject(ctx, "ducks", textObject(mallard.ObjectID, "deleted"), nil)
		requireStatusError(s.T(), err, errors.ErrDeleted)
	})
}

// DeleteObject deletes a live object, which cannot then be deleted again.
func (s *clientSuite) TestDeleteObject() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		mallard := s.createObject(cli, "ducks", textObject(ulid.Zero, "quack"))
		require.NoError(cli.DeleteObject(ctx, "ducks", mallard.ObjectID), "could not delete the object")

		_, err := cli.RetrieveObject(ctx, "ducks", mallard.ObjectID)
		requireStatusError(s.T(), err, errors.ErrDeleted)

		requireStatusError(s.T(), cli.DeleteObject(ctx, "ducks", mallard.ObjectID), errors.ErrNotFound)
		requireStatusError(s.T(), cli.DeleteObject(ctx, "ducks", ulid.MakeSecure()), errors.ErrNotFound)
	})
}

// DestroyObject destroys a live or deleted object, which cannot then be destroyed
// again.
func (s *clientSuite) TestDestroyObject() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		live := s.createObject(cli, "ducks", textObject(ulid.Zero, "live"))
		deleted := s.createObject(cli, "ducks", textObject(ulid.Zero, "deleted"))
		require.NoError(cli.DeleteObject(ctx, "ducks", deleted.ObjectID), "could not delete the object")

		for _, objectID := range []ulid.ULID{live.ObjectID, deleted.ObjectID} {
			require.NoError(cli.DestroyObject(ctx, "ducks", objectID), "could not destroy the object")

			_, err := cli.RetrieveObject(ctx, "ducks", objectID)
			requireStatusError(s.T(), err, errors.ErrDeleted)

			requireStatusError(s.T(), cli.DestroyObject(ctx, "ducks", objectID), errors.ErrNotFound)
		}

		requireStatusError(s.T(), cli.DestroyObject(ctx, "ducks", ulid.MakeSecure()), errors.ErrNotFound)
	})
}

// CountObjects counts the live objects in a collection, but not deleted or destroyed
// objects.
func (s *clientSuite) TestCountObjects() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		count, err := cli.CountObjects(ctx, "ducks")
		require.NoError(err, "could not count the objects of an empty collection")
		require.Zero(count, "expected no objects in a new collection")

		var created []*metadata.Metadata
		for _, doc := range []string{"mallard", "teal", "wigeon", "pintail"} {
			created = append(created, s.createObject(cli, "ducks", textObject(ulid.Zero, doc)))
		}
		require.NoError(cli.DeleteObject(ctx, "ducks", created[0].ObjectID), "could not delete an object")
		require.NoError(cli.DestroyObject(ctx, "ducks", created[1].ObjectID), "could not destroy an object")

		count, err = cli.CountObjects(ctx, "ducks")
		require.NoError(err, "could not count the objects")
		require.Equal(uint64(2), count, "expected only the live objects to be counted")

		_, err = cli.CountObjects(ctx, "geese")
		requireStatusError(s.T(), err, errors.ErrNoCollection)
	})
}

// The names of the object states.
func TestObjectStateString(t *testing.T) {
	tests := []struct {
		state    client.ObjectState
		expected string
	}{
		{client.ObjectNotFound, "not found"},
		{client.ObjectLive, "live"},
		{client.ObjectDeleted, "deleted"},
		{client.ObjectState(42), "ObjectState(42)"},
	}

	for _, tc := range tests {
		t.Run(tc.expected, func(t *testing.T) {
			require.Equal(t, tc.expected, tc.state.String(), "expected the name of the object state")
		})
	}
}
