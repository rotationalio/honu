package store_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// Opens two stores with different process IDs, each holding a "ducks" collection with
// a color index, so that a test can replicate objects between them.
func openReplicas(t *testing.T) (a, b *store.Store, collectionID ulid.ULID) {
	t.Helper()
	a = openStore(t, 1, testRegion)
	b = openStore(t, 2, testRegion)

	for _, db := range []*store.Store{a, b} {
		ducks := &metadata.Collection{Name: "ducks", Indexes: []*metadata.Index{
			{Name: "color", Type: metadata.INDEX, Field: &metadata.Field{Name: "color", Type: metadata.StringField}},
		}}
		require.NoError(t, db.New(ducks), "could not create the ducks collection")
		collectionID = ducks.ID
	}
	return a, b, collectionID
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

// Applies a stored object from another replica, and returns the outcome.
func applyObject(t *testing.T, db *store.Store, collectionID ulid.ULID, obj object.Object) store.Outcome {
	t.Helper()
	meta, err := obj.Metadata()
	require.NoError(t, err, "could not decode the metadata of the object to apply")
	data, err := obj.Data()
	require.NoError(t, err, "could not decode the data of the object to apply")

	var outcome store.Outcome
	err = writeObject(t, db, collectionID, func(c *store.Collection) (err error) {
		outcome, err = c.Apply(meta, data)
		return err
	})
	require.NoError(t, err, "could not apply the object")
	return outcome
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

func lookupColor(t *testing.T, db *store.Store, collectionID ulid.ULID, color string) []ulid.ULID {
	t.Helper()
	return readCollection(t, db, collectionID, func(c *store.Collection) []ulid.ULID {
		ids, err := c.Lookup("color", color)
		require.NoError(t, err, "could not look up the color index")
		return ids
	})
}

func TestCollectionApply(t *testing.T) {
	a, b, ducks := openReplicas(t)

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
			_, err := c.Apply(&metadata.Metadata{ObjectID: id, CollectionID: ulid.MakeSecure(), Version: &metadata.Version{}}, nil)
			return err
		})
		require.ErrorIs(t, err, store.ErrWrongCollection, "expected a version of another collection to be rejected")

		err = writeObject(t, b, ducks, func(c *store.Collection) error {
			_, err := c.Apply(&metadata.Metadata{ObjectID: id, CollectionID: ducks}, nil)
			return err
		})
		require.ErrorIs(t, err, store.ErrNoVersion, "expected metadata without a version to be rejected")
	})
}
