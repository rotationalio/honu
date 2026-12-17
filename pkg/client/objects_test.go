package client_test

import (
	"fmt"
	"io"
	"iter"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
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

// Collects the objects of an iterator, failing the test if it ends with an error.
func (s *clientSuite) collect(objects iter.Seq2[*client.Object, error]) (out []*client.Object) {
	for obj, err := range objects {
		s.Require().NoError(err, "expected the iteration to end without an error")
		out = append(out, obj)
	}
	return out
}

// Returns the object IDs of the objects.
func objectIDs(objects []*client.Object) []ulid.ULID {
	ids := make([]ulid.ULID, 0, len(objects))
	for _, obj := range objects {
		ids = append(ids, obj.Metadata.ObjectID)
	}
	return ids
}

// ListObjects lists the latest version of the objects in a collection in object ID
// order: only live objects by default, deleted and destroyed objects if the options
// include them, and from a start ID.
func (s *clientSuite) TestListObjects() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()
	s.createCollection(cli, "ducks")

	require.Empty(s.collect(cli.ListObjects(ctx, "ducks", nil)), "expected no objects in an empty collection")

	ids := make([]ulid.ULID, 0, 5)
	for _, doc := range []string{"mallard", "teal", "wigeon", "pintail", "gadwall"} {
		ids = append(ids, s.createObject(cli, "ducks", textObject(ulid.Zero, doc)).ObjectID)
	}
	slices.SortFunc(ids, ulid.ULID.Compare)

	require.NoError(cli.DeleteObject(ctx, "ducks", ids[1]), "could not delete an object")
	require.NoError(cli.DestroyObject(ctx, "ducks", ids[3]), "could not destroy an object")

	tests := []struct {
		name     string
		opts     *client.ListOptions
		expected []ulid.ULID
	}{
		{"Live", nil, []ulid.ULID{ids[0], ids[2], ids[4]}},
		{"Tombstones", &client.ListOptions{IncludeTombstones: true}, []ulid.ULID{ids[0], ids[1], ids[2], ids[4]}},
		{"Destroyed", &client.ListOptions{IncludeDestroyed: true}, ids},
		{"Start", &client.ListOptions{Start: ids[2]}, []ulid.ULID{ids[2], ids[4]}},
		{"StartDestroyed", &client.ListOptions{Start: ids[1], IncludeDestroyed: true}, ids[1:]},
	}

	for _, tc := range tests {
		objects := s.collect(cli.ListObjects(ctx, "ducks", tc.opts))
		require.Equal(tc.expected, objectIDs(objects), "expected the objects listed with the %s options", tc.name)
	}

	// The documents and metadata of the listed objects are decoded.
	objects := s.collect(cli.ListObjects(ctx, "ducks", &client.ListOptions{IncludeDestroyed: true}))
	for _, i := range []int{0, 2, 4} {
		require.Equal("text/plain", objects[i].Metadata.MIME, "expected the metadata of a listed live object")
		require.NotEmpty(objects[i].Data, "expected the document of a listed live object")
	}
	require.True(objects[1].Metadata.IsTombstone(), "expected the deleted object to be listed as its tombstone")
	require.True(objects[3].Metadata.IsDestroyed(), "expected the destroyed object to be listed as its destroy marker")

	// A request that fails ends the iteration with its error, before any object.
	var errs int
	for obj, err := range cli.ListObjects(ctx, "geese", nil) {
		require.Nil(obj, "expected no object with an error")
		requireStatusError(s.T(), err, errors.ErrNoCollection)
		errs++
	}
	require.Equal(1, errs, "expected the iteration to yield only the error of the request")
}

// Stopping a list of objects early closes its stream, so that the client can make the
// next request.
func (s *clientSuite) TestListObjectsStopsEarly() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()
	s.createCollection(cli, "ducks")

	for i := range 20 {
		s.createObject(cli, "ducks", textObject(ulid.Zero, fmt.Sprintf("duck %d", i)))
	}

	var read int
	for obj, err := range cli.ListObjects(ctx, "ducks", nil) {
		require.NoError(err, "expected the list to be read without an error")
		require.NotNil(obj, "expected an object")
		read++
		if read == 3 {
			break
		}
	}
	require.Equal(3, read, "expected to stop after the third object")

	count, err := cli.CountObjects(ctx, "ducks")
	require.NoError(err, "expected the client to make a request after stopping a list")
	require.Equal(uint64(20), count, "expected the count of the objects")
}

// ListVersions lists the versions of an object from the newest to the oldest,
// including its tombstone; a destroyed object has only its destroy marker.
func (s *clientSuite) TestListVersions() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()
	s.createCollection(cli, "ducks")

	mallard := s.createObject(cli, "ducks", textObject(ulid.Zero, "v1"))
	for _, doc := range []string{"v2", "v3"} {
		_, err := cli.UpdateObject(ctx, "ducks", textObject(mallard.ObjectID, doc), nil)
		require.NoError(err, "could not update the object")
	}
	require.NoError(cli.DeleteObject(ctx, "ducks", mallard.ObjectID), "could not delete the object")

	versions := s.collect(cli.ListVersions(ctx, "ducks", mallard.ObjectID))
	require.Len(versions, 4, "expected every version of the object, including its tombstone")
	require.True(versions[0].Metadata.IsTombstone(), "expected the newest version to be the tombstone")
	for i, doc := range []string{"v3", "v2", "v1"} {
		require.Equal([]byte(doc), versions[i+1].Data, "expected the versions from the newest to the oldest")
	}
	for i := 1; i < len(versions); i++ {
		require.True(versions[i-1].Metadata.Version.Scalar.After(&versions[i].Metadata.Version.Scalar), "expected each version to be newer than the next")
	}

	// Destroying the object removes its history and leaves its destroy marker.
	require.NoError(cli.DestroyObject(ctx, "ducks", mallard.ObjectID), "could not destroy the object")
	versions = s.collect(cli.ListVersions(ctx, "ducks", mallard.ObjectID))
	require.Len(versions, 1, "expected only the destroy marker of a destroyed object")
	require.True(versions[0].Metadata.IsDestroyed(), "expected the version of a destroyed object to be its destroy marker")

	for obj, err := range cli.ListVersions(ctx, "ducks", ulid.MakeSecure()) {
		require.Nil(obj, "expected no version of an object that was never stored")
		requireStatusError(s.T(), err, errors.ErrNotFound)
	}
}

// RetrieveVersion returns any version of an object, including its tombstone, and fails
// for a version that is not in its history.
func (s *clientSuite) TestRetrieveVersion() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()
	s.createCollection(cli, "ducks")

	first := s.createObject(cli, "ducks", textObject(ulid.Zero, "v1"))
	second, err := cli.UpdateObject(ctx, "ducks", textObject(first.ObjectID, "v2"), nil)
	require.NoError(err, "could not update the object")
	require.NoError(cli.DeleteObject(ctx, "ducks", first.ObjectID), "could not delete the object")

	for _, version := range []struct {
		meta *metadata.Metadata
		doc  string
	}{{first, "v1"}, {second, "v2"}} {
		obj, err := cli.RetrieveVersion(ctx, "ducks", first.ObjectID, version.meta.Version.Scalar)
		require.NoError(err, "could not retrieve version %s", version.meta.Version.Scalar.String())
		require.Equal([]byte(version.doc), obj.Data, "expected the document of version %s", version.meta.Version.Scalar.String())
		require.True(version.meta.Version.Scalar.Equals(&obj.Metadata.Version.Scalar), "expected the requested version")
	}

	versions := s.collect(cli.ListVersions(ctx, "ducks", first.ObjectID))
	tombstone, err := cli.RetrieveVersion(ctx, "ducks", first.ObjectID, versions[0].Metadata.Version.Scalar)
	require.NoError(err, "could not retrieve the tombstone of the deleted object")
	require.True(tombstone.Metadata.IsTombstone(), "expected the tombstone version")

	missing := lamport.Scalar{PID: honutest.PID, VID: 99}
	_, err = cli.RetrieveVersion(ctx, "ducks", first.ObjectID, missing)
	requireStatusError(s.T(), err, errors.ErrVersionNotFound)

	_, err = cli.RetrieveVersion(ctx, "ducks", ulid.MakeSecure(), first.Version.Scalar)
	requireStatusError(s.T(), err, errors.ErrNotFound)
}

// RestoreVersion writes a new version with the document of an earlier version, which
// brings back a deleted object; restoring the latest version writes nothing.
func (s *clientSuite) TestRestoreVersion() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		first := s.createObject(cli, "ducks", textObject(ulid.Zero, "v1"))
		second, err := cli.UpdateObject(ctx, "ducks", textObject(first.ObjectID, "v2"), nil)
		require.NoError(err, "could not update the object")

		restored, err := cli.RestoreVersion(ctx, "ducks", first.ObjectID, first.Version.Scalar)
		require.NoError(err, "could not restore the first version")
		require.True(restored.Version.Scalar.After(&second.Version.Scalar), "expected the restore to write a new version")

		obj, err := cli.RetrieveObject(ctx, "ducks", first.ObjectID)
		require.NoError(err, "could not retrieve the restored object")
		require.Equal([]byte("v1"), obj.Data, "expected the restored version to have the document of the first version")

		latest, err := cli.RestoreVersion(ctx, "ducks", first.ObjectID, restored.Version.Scalar)
		require.NoError(err, "could not restore the latest version")
		require.True(restored.Version.Scalar.Equals(&latest.Version.Scalar), "expected restoring the latest version to write nothing")

		// Restoring an earlier version of a deleted object brings it back.
		require.NoError(cli.DeleteObject(ctx, "ducks", first.ObjectID), "could not delete the object")
		_, err = cli.RestoreVersion(ctx, "ducks", first.ObjectID, second.Version.Scalar)
		require.NoError(err, "could not restore a version of the deleted object")

		state, err := cli.ObjectExists(ctx, "ducks", first.ObjectID)
		require.NoError(err, "could not check that the restored object exists")
		require.Equal(client.ObjectLive, state, "expected the restored object to be live")

		versions := s.collect(cli.ListVersions(ctx, "ducks", first.ObjectID))
		_, err = cli.RestoreVersion(ctx, "ducks", first.ObjectID, versions[1].Metadata.Version.Scalar)
		requireStatusError(s.T(), err, errors.ErrRestoreTombstone)

		_, err = cli.RestoreVersion(ctx, "ducks", first.ObjectID, lamport.Scalar{PID: honutest.PID, VID: 99})
		requireStatusError(s.T(), err, errors.ErrVersionNotFound)

		_, err = cli.RestoreVersion(ctx, "ducks", ulid.MakeSecure(), first.Version.Scalar)
		requireStatusError(s.T(), err, errors.ErrNotFound)
	})
}

// A list whose stream is cut off before its status frame, or that the server ends
// early, ends with an error after the objects that were read.
func TestListObjectsIncomplete(t *testing.T) {
	objects := []object.Object{testObject(t, "a"), testObject(t, "b")}

	tests := []struct {
		name  string
		body  func(w io.Writer)
		check func(t *testing.T, err error)
	}{
		{
			name: "Truncated",
			body: func(w io.Writer) { writeObjects(w, objects...) },
			check: func(t *testing.T, err error) {
				require.ErrorIs(t, err, client.ErrTruncatedStream, "expected a stream without its status frame to be truncated")
			},
		},
		{
			name: "EndedEarly",
			body: func(w io.Writer) { writeObjects(w, objects...); writeStatus(w, 500, "internal server error", 2) },
			check: func(t *testing.T, err error) {
				requireStatusError(t, err, &errors.StatusError{Code: 500, Message: "internal server error"})
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", mime.HONU.ContentType())
				tc.body(w)
			}))

			var (
				read []*client.Object
				last error
			)
			for obj, err := range newAPI(t, srv).ListObjects(t.Context(), "ducks", nil) {
				if err != nil {
					last = err
					continue
				}
				read = append(read, obj)
			}

			require.Len(t, read, len(objects), "expected the objects read before the end of the stream")
			tc.check(t, last)
		})
	}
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

// RetrieveObject, RetrieveMetadata, and RetrieveVersion with IfNoneMatch return
// ErrNotModified and no value when an entity tag matches the version they read. The
// latest version is not modified by the ETag of an earlier version.
func (s *clientSuite) TestRetrieveObjectIfNoneMatch() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()
		s.createCollection(cli, "ducks")

		first := s.createObject(cli, "ducks", textObject(ulid.Zero, "v1"))
		second, err := cli.UpdateObject(ctx, "ducks", textObject(first.ObjectID, "v2"), nil)
		require.NoError(err, "could not update the object")
		latest := second.Version.Scalar

		obj, err := cli.RetrieveObject(ctx, "ducks", first.ObjectID, client.IfNoneMatch(latest))
		require.ErrorIs(err, client.ErrNotModified, "expected the latest ETag to match the object")
		require.Nil(obj, "expected no object when it is not modified")

		meta, err := cli.RetrieveMetadata(ctx, "ducks", first.ObjectID, client.IfNoneMatch(latest))
		require.ErrorIs(err, client.ErrNotModified, "expected the latest ETag to match the metadata")
		require.Nil(meta, "expected no metadata when it is not modified")

		earlier := first.Version.Scalar
		obj, err = cli.RetrieveObject(ctx, "ducks", first.ObjectID, client.IfNoneMatch(earlier))
		require.NoError(err, "expected the ETag of an earlier version to retrieve the latest version")
		require.Equal([]byte("v2"), obj.Data, "expected the document of the latest version")

		for _, version := range []*metadata.Metadata{first, second} {
			obj, err := cli.RetrieveVersion(ctx, "ducks", first.ObjectID, version.Version.Scalar, client.IfNoneMatch(version.Version.Scalar))
			require.ErrorIs(err, client.ErrNotModified, "expected the ETag of version %s to match it", version.Version.Scalar.String())
			require.Nil(obj, "expected no object for version %s", version.Version.Scalar.String())
		}

		require.NoError(cli.DeleteObject(ctx, "ducks", first.ObjectID), "could not delete the object")
		_, err = cli.RetrieveObject(ctx, "ducks", first.ObjectID, client.IfNoneMatch("*"))
		requireStatusError(s.T(), err, errors.ErrDeleted)
		_, err = cli.RetrieveMetadata(ctx, "ducks", first.ObjectID, client.IfNoneMatch("*"))
		requireStatusError(s.T(), err, errors.ErrDeleted)
	})
}
