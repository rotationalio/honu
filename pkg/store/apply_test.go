package store_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// Opens two stores with different process IDs, each holding a "ducks" collection with
// a color index of the given type, so that a test can replicate objects between them.
func openReplicas(t *testing.T, indexType metadata.IndexType) (a, b *store.Store, collectionID ulid.ULID) {
	t.Helper()
	a = openStore(t, 1, testRegion)
	b = openStore(t, 2, testRegion)

	for _, db := range []*store.Store{a, b} {
		collectionID = createDucks(t, db, indexType)
	}
	return a, b, collectionID
}

// Creates the "ducks" collection, with a color index of the given type, in the store.
func createDucks(t *testing.T, db *store.Store, indexType metadata.IndexType) ulid.ULID {
	t.Helper()
	ducks := &metadata.Collection{Name: "ducks", Indexes: []*metadata.Index{
		{Name: "color", Type: indexType, Field: &metadata.Field{Name: "color", Type: metadata.StringField}},
	}}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")
	return ducks.ID
}

// Returns the stored object, with its metadata and data, of the latest version.
func latestObject(t *testing.T, db *store.Store, collectionID, id ulid.ULID) object.Object {
	t.Helper()
	return readCollection(t, db, collectionID, func(c *store.Collection) object.Object {
		obj, err := c.Retrieve(id, nil)
		require.NoError(t, err, "could not retrieve the latest version of the object")
		return obj
	})
}

// Returns the latest stored version of the object, which may be a tombstone, read
// directly from the collection bucket because Retrieve does not return tombstones.
func latestStoredObject(t *testing.T, db *store.Store, collectionID, id ulid.ULID) object.Object {
	t.Helper()
	var obj object.Object
	err := db.DB().View(func(tx *bbolt.Tx) error {
		// Keys are the object ID followed by the version scalar, so the last key with the
		// ID prefix is the latest version.
		cursor := tx.Bucket(collectionID[:]).Cursor()
		for k, v := cursor.Seek(id[:]); k != nil && bytes.HasPrefix(k, id[:]); k, v = cursor.Next() {
			obj = object.Object(bytes.Clone(v))
		}
		return nil
	})
	require.NoError(t, err, "could not read the stored versions of the object")
	require.NotNil(t, obj, "expected the object to have a stored version")
	return obj
}

// Applies a stored object from another replica, and returns the outcome.
func applyObject(t *testing.T, db *store.Store, collectionID ulid.ULID, obj object.Object) store.Outcome {
	t.Helper()
	outcome, _ := applyObjectConflicts(t, db, collectionID, obj)
	return outcome
}

// Applies a stored object from another replica, and returns the outcome and conflicts.
func applyObjectConflicts(t *testing.T, db *store.Store, collectionID ulid.ULID, obj object.Object) (store.Outcome, []store.Conflict) {
	t.Helper()
	meta, err := obj.Metadata()
	require.NoError(t, err, "could not decode the metadata of the object to apply")
	data, err := obj.Data()
	require.NoError(t, err, "could not decode the data of the object to apply")

	var (
		outcome   store.Outcome
		conflicts []store.Conflict
	)
	err = writeObject(t, db, collectionID, func(c *store.Collection) (err error) {
		outcome, conflicts, err = c.Apply(meta, data)
		return err
	})
	require.NoError(t, err, "could not apply the object")
	return outcome, conflicts
}

func createJSON(t *testing.T, db *store.Store, collectionID, id ulid.ULID, data string) {
	t.Helper()
	err := writeObject(t, db, collectionID, func(c *store.Collection) error {
		return c.Create(&metadata.Metadata{ObjectID: id, MIME: "application/json"}, []byte(data))
	})
	require.NoError(t, err, "could not create the object")
}

func updateJSON(t *testing.T, db *store.Store, collectionID, id ulid.ULID, data string) {
	t.Helper()
	err := writeObject(t, db, collectionID, func(c *store.Collection) error {
		return c.Update(&metadata.Metadata{ObjectID: id, MIME: "application/json"}, []byte(data), nil)
	})
	require.NoError(t, err, "could not update the object")
}

func deleteObject(t *testing.T, db *store.Store, collectionID, id ulid.ULID) {
	t.Helper()
	err := writeObject(t, db, collectionID, func(c *store.Collection) error {
		return c.Delete(id)
	})
	require.NoError(t, err, "could not delete the object")
}

func destroyObject(t *testing.T, db *store.Store, collectionID, id ulid.ULID) {
	t.Helper()
	err := writeObject(t, db, collectionID, func(c *store.Collection) error {
		return c.Destroy(id)
	})
	require.NoError(t, err, "could not destroy the object")
}

func lookupColor(t *testing.T, db *store.Store, collectionID ulid.ULID, color string) []ulid.ULID {
	t.Helper()
	return readCollection(t, db, collectionID, func(c *store.Collection) []ulid.ULID {
		ids, err := c.Lookup("color", color)
		require.NoError(t, err, "could not look up the color index")
		return ids
	})
}

func TestCollectionApply(t *testing.T) {
	a, b, ducks := openReplicas(t, metadata.INDEX)

	t.Run("NewerApplied", func(t *testing.T) {
		id := ulid.MakeSecure()
		createJSON(t, a, ducks, id, `{"color":"green"}`)

		obj := latestObject(t, a, ducks, id)
		require.Equal(t, store.Applied, applyObject(t, b, ducks, obj), "expected a version that is later than nothing to be applied")

		// The applied version is stored exactly as sent, so the bytes of the stored object
		// match on both replicas.
		require.Equal(t, []byte(obj), []byte(latestObject(t, b, ducks, id)), "expected the applied version to be stored exactly as sent")
	})

	t.Run("OlderSkipped", func(t *testing.T) {
		id := ulid.MakeSecure()
		createJSON(t, a, ducks, id, `{"color":"green"}`)
		older := latestObject(t, a, ducks, id)

		updateJSON(t, a, ducks, id, `{"color":"teal"}`)
		newer := latestObject(t, a, ducks, id)

		require.Equal(t, store.Applied, applyObject(t, b, ducks, newer), "expected the newer version to be applied")
		require.Equal(t, store.Skipped, applyObject(t, b, ducks, older), "expected an older version to be skipped")
		require.Equal(t, []byte(newer), []byte(latestObject(t, b, ducks, id)), "expected the latest version to be unchanged by a skipped version")
	})

	t.Run("SameVersionSkipped", func(t *testing.T) {
		id := ulid.MakeSecure()
		createJSON(t, a, ducks, id, `{"color":"green"}`)

		obj := latestObject(t, a, ducks, id)
		require.Equal(t, store.Applied, applyObject(t, b, ducks, obj), "expected the first copy to be applied")
		require.Equal(t, store.Skipped, applyObject(t, b, ducks, obj), "expected a repeated copy of the same version to be skipped")
	})

	t.Run("EqualVIDHigherPIDStomps", func(t *testing.T) {
		// Both replicas create the same object concurrently, so both versions are version
		// 1 and differ only in their process IDs. The higher process ID wins on both.
		id := ulid.MakeSecure()
		createJSON(t, a, ducks, id, `{"color":"green"}`)
		createJSON(t, b, ducks, id, `{"color":"teal"}`)

		fromA := latestObject(t, a, ducks, id)
		fromB := latestObject(t, b, ducks, id)

		require.Equal(t, store.Stomped, applyObject(t, a, ducks, fromB), "expected the version with the higher process ID to replace a version with the same version ID")
		require.Equal(t, store.Skipped, applyObject(t, b, ducks, fromA), "expected the version with the lower process ID to be skipped")
		require.Equal(t, []byte(fromB), []byte(latestObject(t, a, ducks, id)), "expected replica a to converge on the higher process ID")
		require.Equal(t, []byte(fromB), []byte(latestObject(t, b, ducks, id)), "expected replica b to keep the higher process ID")
	})

	t.Run("IndexesFollowLatest", func(t *testing.T) {
		id := ulid.MakeSecure()
		createJSON(t, a, ducks, id, `{"color":"green"}`)
		green := latestObject(t, a, ducks, id)
		updateJSON(t, a, ducks, id, `{"color":"teal"}`)
		teal := latestObject(t, a, ducks, id)

		// Use a fresh replica so that the object has no entries from earlier subtests.
		third := openStore(t, 3, testRegion)
		require.NoError(t, third.New(&metadata.Collection{Name: "ducks", Indexes: []*metadata.Index{
			{Name: "color", Type: metadata.INDEX, Field: &metadata.Field{Name: "color", Type: metadata.StringField}},
		}}), "could not create the ducks collection on the third replica")

		require.Equal(t, store.Applied, applyObject(t, third, ducks, green), "expected the first version to be applied")
		require.Equal(t, []ulid.ULID{id}, lookupColor(t, third, ducks, "green"), "expected the applied version to be indexed")

		require.Equal(t, store.Applied, applyObject(t, third, ducks, teal), "expected the later version to be applied")
		require.Empty(t, lookupColor(t, third, ducks, "green"), "expected the replaced version to be removed from the index")
		require.Equal(t, []ulid.ULID{id}, lookupColor(t, third, ducks, "teal"), "expected the latest version to be indexed")

		require.Equal(t, store.Skipped, applyObject(t, third, ducks, green), "expected the older version to be skipped")
		require.Empty(t, lookupColor(t, third, ducks, "green"), "expected a skipped version to leave the index unchanged")
		require.Equal(t, []ulid.ULID{id}, lookupColor(t, third, ducks, "teal"), "expected a skipped version to leave the index unchanged")
	})

	t.Run("Invalid", func(t *testing.T) {
		id := ulid.MakeSecure()
		err := writeObject(t, b, ducks, func(c *store.Collection) error {
			_, _, err := c.Apply(&metadata.Metadata{ObjectID: id, CollectionID: ulid.MakeSecure(), Version: &metadata.Version{}}, nil)
			return err
		})
		require.ErrorIs(t, err, store.ErrWrongCollection, "expected a version of another collection to be rejected")

		err = writeObject(t, b, ducks, func(c *store.Collection) error {
			_, _, err := c.Apply(&metadata.Metadata{ObjectID: id, CollectionID: ducks}, nil)
			return err
		})
		require.ErrorIs(t, err, store.ErrNoVersion, "expected metadata without a version to be rejected")
	})
}

func TestCollectionApplyConflicts(t *testing.T) {
	t.Run("LaterVersionKeepsEntry", func(t *testing.T) {
		a, b, ducks := openReplicas(t, metadata.UNIQUE)

		// Both replicas create an object with the same unique color. The object on replica
		// b has process ID 2, so its version is later than the one on replica a, which has
		// process ID 1. Both versions are version 1.
		x, y := ulid.MakeSecure(), ulid.MakeSecure()
		createJSON(t, a, ducks, x, `{"color":"red"}`)
		createJSON(t, b, ducks, y, `{"color":"red"}`)
		fromA := latestObject(t, a, ducks, x)
		fromB := latestObject(t, b, ducks, y)

		outcome, conflicts := applyObjectConflicts(t, a, ducks, fromB)
		require.Equal(t, store.Applied, outcome, "expected the later version to be applied")
		require.Equal(t, []store.Conflict{{Index: "color", Winner: y, Loser: x, Replicated: true}}, conflicts, "expected the later version to take the unique value from the earlier one")
		require.Equal(t, []ulid.ULID{y}, lookupColor(t, a, ducks, "red"), "expected the later version to hold the unique value on replica a")

		outcome, conflicts = applyObjectConflicts(t, b, ducks, fromA)
		require.Equal(t, store.Applied, outcome, "expected the earlier version to be stored on replica b")
		require.Equal(t, []store.Conflict{{Index: "color", Winner: y, Loser: x, Replicated: false}}, conflicts, "expected the earlier version to lose the unique value on replica b")
		require.Equal(t, []ulid.ULID{y}, lookupColor(t, b, ducks, "red"), "expected replica b to keep the later version's entry")
		require.Equal(t, []byte(fromA), []byte(latestObject(t, b, ducks, x)), "expected the losing object to be stored exactly as sent")

		// The losing object has no entry for the value, but it still has the value, so a
		// local write that keeps the value is rejected while the other object holds it.
		err := writeObject(t, b, ducks, func(c *store.Collection) error {
			return c.Update(&metadata.Metadata{ObjectID: x, MIME: "application/json"}, []byte(`{"color":"red"}`), nil)
		})
		require.ErrorIs(t, err, errors.ErrUniqueConflict, "expected a local write of the losing object to be rejected while the other object holds the value")

		// When the winner is deleted, the loser stays unindexed until it is next written.
		deleteObject(t, a, ducks, y)
		outcome, conflicts = applyObjectConflicts(t, b, ducks, latestStoredObject(t, a, ducks, y))
		require.Equal(t, store.Applied, outcome, "expected the deletion of the winner to be applied")
		require.Empty(t, conflicts, "expected a deletion to cause no conflicts")
		require.Empty(t, lookupColor(t, b, ducks, "red"), "expected the loser to stay unindexed after the winner is deleted")

		updateJSON(t, b, ducks, x, `{"color":"red"}`)
		require.Equal(t, []ulid.ULID{x}, lookupColor(t, b, ducks, "red"), "expected the loser to be indexed when it is next written")
	})

	t.Run("EqualVersionsTieBreakByObjectID", func(t *testing.T) {
		// Two objects with the same version (version 1, process ID 1) and the same unique
		// color meet on two replicas. Both replicas must keep the object with the larger ID.
		a, _, ducks := openReplicas(t, metadata.UNIQUE)
		c := openStore(t, 1, testRegion)
		createDucks(t, c, metadata.UNIQUE)

		x, z := ulid.MakeSecure(), ulid.MakeSecure()
		createJSON(t, a, ducks, x, `{"color":"red"}`)
		createJSON(t, c, ducks, z, `{"color":"red"}`)
		fromA := latestObject(t, a, ducks, x)
		fromC := latestObject(t, c, ducks, z)

		winner, loser := z, x
		if bytes.Compare(x[:], z[:]) > 0 {
			winner, loser = x, z
		}
		// On each replica the replicated version is the one from the other replica, so it
		// wins on a exactly when z is the winner, and on c exactly when x is.
		_, conflicts := applyObjectConflicts(t, a, ducks, fromC)
		require.Equal(t, []store.Conflict{{Index: "color", Winner: winner, Loser: loser, Replicated: winner == z}}, conflicts, "expected the larger object ID to win on replica a")
		_, conflicts = applyObjectConflicts(t, c, ducks, fromA)
		require.Equal(t, []store.Conflict{{Index: "color", Winner: winner, Loser: loser, Replicated: winner == x}}, conflicts, "expected the larger object ID to win on replica c")

		require.Equal(t, []ulid.ULID{winner}, lookupColor(t, a, ducks, "red"), "expected replica a to index the winner")
		require.Equal(t, []ulid.ULID{winner}, lookupColor(t, c, ducks, "red"), "expected replica c to index the winner")
	})
}

func TestCollectionApplyDestroy(t *testing.T) {
	t.Run("MarkerRemovesHistory", func(t *testing.T) {
		a, b, ducks := openReplicas(t, metadata.INDEX)
		id := ulid.MakeSecure()
		createJSON(t, a, ducks, id, `{"color":"green"}`)
		green := latestObject(t, a, ducks, id)
		updateJSON(t, a, ducks, id, `{"color":"teal"}`)
		teal := latestObject(t, a, ducks, id)

		require.Equal(t, store.Applied, applyObject(t, b, ducks, green), "expected the first version to be applied")
		require.Equal(t, store.Applied, applyObject(t, b, ducks, teal), "expected the second version to be applied")
		require.Len(t, storedObjectVersions(t, b, ducks, id), 2, "expected replica b to hold both versions before the destroy")

		destroyObject(t, a, ducks, id)
		marker := latestStoredObject(t, a, ducks, id)
		require.Equal(t, store.Applied, applyObject(t, b, ducks, marker), "expected the destroy marker to be applied")
		require.Len(t, storedObjectVersions(t, b, ducks, id), 1, "expected only the destroy marker to remain on replica b")
		require.Equal(t, []byte(marker), []byte(latestStoredObject(t, b, ducks, id)), "expected the destroy marker to be stored exactly as sent")
		require.Empty(t, lookupColor(t, b, ducks, "teal"), "expected the destroyed object to have no index entries")
	})

	t.Run("MarkerForUnknownObject", func(t *testing.T) {
		a, b, ducks := openReplicas(t, metadata.INDEX)
		id := ulid.MakeSecure()
		createJSON(t, a, ducks, id, `{"color":"green"}`)
		green := latestObject(t, a, ducks, id)
		destroyObject(t, a, ducks, id)
		marker := latestStoredObject(t, a, ducks, id)

		// Replica b never had the object, but it stores the marker so that the older live
		// version from replica a is skipped and cannot recreate the object.
		require.Equal(t, store.Applied, applyObject(t, b, ducks, marker), "expected the destroy marker to be stored on a replica without the object")
		require.Equal(t, store.Skipped, applyObject(t, b, ducks, green), "expected an older live version not to recreate the destroyed object")
		require.Len(t, storedObjectVersions(t, b, ducks, id), 1, "expected only the destroy marker to remain on replica b")
	})

	t.Run("LaterUpdateKeepsObject", func(t *testing.T) {
		a, b, ducks := openReplicas(t, metadata.INDEX)
		id := ulid.MakeSecure()
		createJSON(t, a, ducks, id, `{"color":"green"}`)
		require.Equal(t, store.Applied, applyObject(t, b, ducks, latestObject(t, a, ducks, id)), "expected the first version to be applied")

		destroyObject(t, a, ducks, id)
		marker := latestStoredObject(t, a, ducks, id)

		// Replica b updates the object after it applied the first version. Its new version
		// has the same version ID as the marker but a higher process ID, so it is later.
		updateJSON(t, b, ducks, id, `{"color":"teal"}`)
		local := latestObject(t, b, ducks, id)

		require.Equal(t, store.Skipped, applyObject(t, b, ducks, marker), "expected a destroy marker that is older than a local update to be skipped")
		require.Equal(t, []byte(local), []byte(latestObject(t, b, ducks, id)), "expected the later local update to keep the object")
		require.Len(t, storedObjectVersions(t, b, ducks, id), 2, "expected the history to be kept when the marker is skipped")
	})
}

// Returns the latest stored version of the collection's metadata, which may be a
// tombstone, read directly from the system collections bucket.
func latestCollectionStored(t *testing.T, db *store.Store, collectionID ulid.ULID) *metadata.Collection {
	t.Helper()
	var info *metadata.Collection
	err := db.DB().View(func(tx *bbolt.Tx) error {
		cursor := tx.Bucket(store.SystemCollections[:]).Cursor()
		for k, v := cursor.Seek(collectionID[:]); k != nil && bytes.HasPrefix(k, collectionID[:]); k, v = cursor.Next() {
			info = &metadata.Collection{}
			if err := object.UnmarshalSystem(object.Object(bytes.Clone(v)), info); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err, "could not read the stored collection metadata")
	require.NotNil(t, info, "expected the collection to have stored metadata")
	return info
}

// Reports whether the collection's bucket exists in the store.
func collectionBucketExists(t *testing.T, db *store.Store, collectionID ulid.ULID) bool {
	t.Helper()
	var exists bool
	err := db.DB().View(func(tx *bbolt.Tx) error {
		exists = tx.Bucket(collectionID[:]) != nil
		return nil
	})
	require.NoError(t, err, "could not read the collection bucket")
	return exists
}

// Returns a version of the collection that a replica with the process ID creates after
// the latest stored version, with the given indexes.
func nextCollectionVersion(t *testing.T, latest *metadata.Collection, pid lamport.PID, indexes []*metadata.Index) *metadata.Collection {
	t.Helper()
	parent := latest.Version.Scalar
	next := *latest
	next.Indexes = indexes
	next.Version = &metadata.Version{
		Scalar:  pid.Next(&parent),
		Region:  testRegion,
		Parent:  &parent,
		Created: time.Now(),
	}
	return &next
}

func TestStoreApplyCollection(t *testing.T) {
	// Creates a "ducks" collection without indexes and returns its ID.
	createPlain := func(t *testing.T, db *store.Store) ulid.ULID {
		t.Helper()
		ducks := &metadata.Collection{Name: "ducks"}
		require.NoError(t, db.New(ducks), "could not create the ducks collection")
		return ducks.ID
	}

	colorIndex := func(collectionID ulid.ULID, indexType metadata.IndexType) *metadata.Index {
		return &metadata.Index{
			ID:    store.IndexID(collectionID, "color"),
			Name:  "color",
			Type:  indexType,
			Field: &metadata.Field{Name: "color", Type: metadata.StringField},
		}
	}

	t.Run("CreateFromPeer", func(t *testing.T) {
		a := openStore(t, 1, testRegion)
		b := openStore(t, 2, testRegion)
		ducks := createDucks(t, a, metadata.INDEX)

		outcome, err := b.ApplyCollection(latestCollectionStored(t, a, ducks))
		require.NoError(t, err, "could not apply the collection")
		require.Equal(t, store.Applied, outcome, "expected a new collection to be applied")

		exists, err := b.Has("ducks")
		require.NoError(t, err, "could not check whether the collection exists")
		require.True(t, exists, "expected the applied collection to exist on replica b")

		id := ulid.MakeSecure()
		createJSON(t, b, ducks, id, `{"color":"red"}`)
		require.Equal(t, []ulid.ULID{id}, lookupColor(t, b, ducks, "red"), "expected the index of the applied collection to work")
	})

	t.Run("DropFromPeer", func(t *testing.T) {
		a := openStore(t, 1, testRegion)
		b := openStore(t, 2, testRegion)
		ducks := createDucks(t, a, metadata.INDEX)
		_, err := b.ApplyCollection(latestCollectionStored(t, a, ducks))
		require.NoError(t, err, "could not apply the collection")

		id := ulid.MakeSecure()
		createJSON(t, b, ducks, id, `{"color":"red"}`)
		live := latestCollectionStored(t, a, ducks)

		require.NoError(t, a.Drop("ducks"), "could not drop the collection on replica a")
		tombstone := latestCollectionStored(t, a, ducks)
		require.True(t, tombstone.IsTombstone(), "expected the drop to store a tombstone")

		outcome, err := b.ApplyCollection(tombstone)
		require.NoError(t, err, "could not apply the tombstone")
		require.Equal(t, store.Applied, outcome, "expected the drop to be applied")
		require.False(t, collectionBucketExists(t, b, ducks), "expected the collection bucket to be deleted on replica b")

		exists, err := b.Has("ducks")
		require.NoError(t, err, "could not check whether the collection exists")
		require.False(t, exists, "expected the dropped collection not to exist on replica b")

		// A replica that never had the collection stores the tombstone, so that an older live
		// version cannot recreate it.
		c := openStore(t, 3, testRegion)
		require.Equal(t, store.Applied, mustApplyCollection(t, c, tombstone), "expected the tombstone to be stored on a replica without the collection")
		require.Equal(t, store.Skipped, mustApplyCollection(t, c, live), "expected an older live version not to recreate the dropped collection")
	})

	t.Run("IndexesFollowPeer", func(t *testing.T) {
		a := openStore(t, 1, testRegion)
		b := openStore(t, 2, testRegion)
		ducks := createPlain(t, a)
		require.Equal(t, store.Applied, mustApplyCollection(t, b, latestCollectionStored(t, a, ducks)), "expected the collection to be applied")

		id := ulid.MakeSecure()
		createJSON(t, b, ducks, id, `{"color":"red"}`)

		// A peer adds an index. The objects already on replica b are indexed when it is applied.
		withIndex := nextCollectionVersion(t, latestCollectionStored(t, a, ducks), 3, []*metadata.Index{colorIndex(ducks, metadata.INDEX)})
		require.Equal(t, store.Applied, mustApplyCollection(t, b, withIndex), "expected the version with the new index to be applied")
		require.Equal(t, []ulid.ULID{id}, lookupColor(t, b, ducks, "red"), "expected the existing objects to be indexed by the new index")

		// The peer removes the index, so its lookups are gone.
		without := nextCollectionVersion(t, withIndex, 3, nil)
		require.Equal(t, store.Applied, mustApplyCollection(t, b, without), "expected the version without the index to be applied")
		readCollection(t, b, ducks, func(c *store.Collection) error {
			_, err := c.Lookup("color", "red")
			require.ErrorIs(t, err, errors.ErrNoIndex, "expected the removed index to be gone")
			return nil
		})

		require.Equal(t, store.Skipped, mustApplyCollection(t, b, withIndex), "expected an older version to be skipped")
	})

	t.Run("ChangedIndexRebuilt", func(t *testing.T) {
		a := openStore(t, 1, testRegion)
		b := openStore(t, 2, testRegion)
		ducks := createPlain(t, a)
		require.Equal(t, store.Applied, mustApplyCollection(t, b, latestCollectionStored(t, a, ducks)), "expected the collection to be applied")

		id := ulid.MakeSecure()
		createJSON(t, b, ducks, id, `{"color":"red"}`)

		// The peer changes the index from INDEX to UNIQUE. Its entries are rebuilt, so the
		// value of the one object is a unique entry.
		asIndex := nextCollectionVersion(t, latestCollectionStored(t, a, ducks), 3, []*metadata.Index{colorIndex(ducks, metadata.INDEX)})
		require.Equal(t, store.Applied, mustApplyCollection(t, b, asIndex), "expected the INDEX version to be applied")

		asUnique := nextCollectionVersion(t, asIndex, 3, []*metadata.Index{colorIndex(ducks, metadata.UNIQUE)})
		require.Equal(t, store.Applied, mustApplyCollection(t, b, asUnique), "expected the UNIQUE version to be applied")
		require.Equal(t, []ulid.ULID{id}, lookupColor(t, b, ducks, "red"), "expected the rebuilt UNIQUE index to hold the object")
	})

	t.Run("UniqueBackfillConflictRejected", func(t *testing.T) {
		a := openStore(t, 1, testRegion)
		b := openStore(t, 2, testRegion)
		ducks := createPlain(t, a)
		require.Equal(t, store.Applied, mustApplyCollection(t, b, latestCollectionStored(t, a, ducks)), "expected the collection to be applied")

		// Two objects share a color, so a UNIQUE index cannot be built from them.
		createJSON(t, b, ducks, ulid.MakeSecure(), `{"color":"red"}`)
		createJSON(t, b, ducks, ulid.MakeSecure(), `{"color":"red"}`)

		prev := latestCollectionStored(t, a, ducks)
		unique := nextCollectionVersion(t, prev, 3, []*metadata.Index{colorIndex(ducks, metadata.UNIQUE)})
		_, err := b.ApplyCollection(unique)
		require.ErrorIs(t, err, errors.ErrUniqueConflict, "expected a UNIQUE index that the objects violate to be rejected")

		// The apply is rolled back, so replica b keeps its previous collection version.
		require.Equal(t, prev.Version.Scalar, latestCollectionStored(t, b, ducks).Version.Scalar, "expected the failed apply to leave the collection unchanged")
	})

	t.Run("Invalid", func(t *testing.T) {
		a := openStore(t, 1, testRegion)
		ducks := createPlain(t, a)
		latest := latestCollectionStored(t, a, ducks)

		noVersion := *latest
		noVersion.Version = nil
		_, err := a.ApplyCollection(&noVersion)
		require.ErrorIs(t, err, store.ErrNoVersion, "expected a collection without a version to be rejected")

		other := nextCollectionVersion(t, latest, 3, nil)
		other.ID = ulid.MakeSecure()
		_, err = a.ApplyCollection(other)
		require.ErrorIs(t, err, store.ErrCollectionMismatch, "expected a collection whose ID is not derived from its name to be rejected")
	})
}

// Applies the collection from a peer and fails the test on an error.
func mustApplyCollection(t *testing.T, db *store.Store, info *metadata.Collection) store.Outcome {
	t.Helper()
	outcome, err := db.ApplyCollection(info)
	require.NoError(t, err, "could not apply the collection")
	return outcome
}
