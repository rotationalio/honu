package store_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// Regression tests: collection metadata is stored as a system object keyed by the
// versioned key of the collection, so Collections and Drop must decode it with
// object.UnmarshalSystem, find versions by the key prefix, and use the latest version.
func TestCollectionsAndDrop(t *testing.T) {
	db := openCollectionsStore(t)

	collections, err := db.Collections()
	require.NoError(t, err, "could not list the collections of an empty store")
	require.Empty(t, collections, "expected system collections to be excluded from the collections list")

	names := []string{"ducks", "geese", "swans", "herons"}
	ids := make(map[string]ulid.ULID, len(names))
	for _, name := range names {
		info := &metadata.Collection{Name: name}
		require.NoError(t, db.New(info), "could not create collection %q", name)
		require.Equal(t, uint32(testPID), info.Version.Scalar.PID, "expected collection %q to be stamped with the store's PID", name)
		require.Equal(t, testRegion, info.Version.Region, "expected collection %q to be stamped with the store's region", name)
		ids[name] = info.ID
	}

	// Add newer versions of ducks so that it has three versions; the latest version
	// is identified by its flags.
	latestDucks := putVersions(t, db, ids["ducks"], 2)
	require.Equal(t, uint8(2), latestDucks.Flags, "expected the latest ducks version to have the flags of the last version written")
	require.Len(t, storedVersions(t, db, ids["ducks"]), 3, "expected ducks to have three stored versions")

	t.Run("Collections", func(t *testing.T) {
		collections, err := db.Collections()
		require.NoError(t, err, "could not list the collections")
		require.Len(t, collections, len(names), "expected only one version of each collection to be listed")

		seen := make(map[string]bool, len(names))
		for _, c := range collections {
			require.Contains(t, names, c.Name, "expected only created collections to be listed")
			require.False(t, seen[c.Name], "expected collection %q to be listed only once", c.Name)
			require.False(t, c.IsTombstone(), "expected collection %q not to be a tombstone", c.Name)
			seen[c.Name] = true

			if c.Name == "ducks" {
				require.Equal(t, latestDucks.Version.Scalar, c.Version.Scalar, "expected the latest version of ducks to be listed")
				require.Equal(t, latestDucks.Flags, c.Flags, "expected the latest metadata of ducks to be listed")
			}
		}
	})

	tests := []struct {
		name       string
		collection string
		identifier any
		latest     *lamport.Scalar // the expected parent of the tombstone, nil if not checked
	}{
		{"multiple versions by name", "ducks", "ducks", &latestDucks.Version.Scalar},
		{"single version by name", "geese", "geese", nil},
		{"single version by ID", "swans", ids["swans"], nil},
	}

	dropped := make(map[string]bool, len(tests))
	for _, tc := range tests {
		t.Run("Drop "+tc.name, func(t *testing.T) {
			require.NoError(t, db.Drop(tc.identifier), "could not drop collection %q", tc.collection)
			dropped[tc.collection] = true

			// Every prior version is deleted and only the tombstone remains.
			versions := storedVersions(t, db, ids[tc.collection])
			require.Len(t, versions, 1, "expected only the tombstone version of %q to remain", tc.collection)
			require.True(t, versions[0].IsTombstone(), "expected the remaining version of %q to be a tombstone", tc.collection)
			require.Equal(t, uint32(testPID), versions[0].Version.Scalar.PID, "expected the tombstone of %q to be stamped with the store's PID", tc.collection)
			require.Equal(t, testRegion, versions[0].Version.Region, "expected the tombstone of %q to be stamped with the store's region", tc.collection)

			if tc.latest != nil {
				require.NotNil(t, versions[0].Version.Parent, "expected the tombstone of %q to have a parent version", tc.collection)
				require.Equal(t, *tc.latest, *versions[0].Version.Parent, "expected the tombstone of %q to follow its latest version", tc.collection)
				require.True(t, versions[0].Version.Scalar.After(tc.latest), "expected the tombstone of %q to be a later version than its latest version", tc.collection)
			}

			// Dropped collections are not listed.
			collections, err := db.Collections()
			require.NoError(t, err, "could not list the collections after a drop")
			require.Len(t, collections, len(names)-len(dropped), "expected dropped collections to be excluded from the list")
			for _, c := range collections {
				require.False(t, dropped[c.Name], "expected dropped collection %q not to be listed", c.Name)
			}

			// A dropped collection cannot be dropped again by name or ID.
			require.ErrorIs(t, db.Drop(tc.collection), errors.ErrNoCollection, "expected dropping %q again by name to fail", tc.collection)
			require.ErrorIs(t, db.Drop(ids[tc.collection]), errors.ErrNoCollection, "expected dropping %q again by ID to fail", tc.collection)
		})
	}
}

// The identity of the store opened by openCollectionsStore. These are variables
// because the x/region package declares its regions as variables.
var (
	testPID    = lamport.PID(8)
	testRegion = region.DEVELOPMENT
)

// Opens a writable store in a temporary directory for the collection tests.
func openCollectionsStore(t *testing.T) *store.Store {
	t.Helper()
	conf := config.Config{
		PID:    uint32(testPID),
		Region: testRegion,
		Store: config.StoreConfig{
			DataPath: filepath.Join(t.TempDir(), "honu-test.db"),
			ReadOnly: false,
		},
	}

	db, err := store.Open(&conf)
	require.NoError(t, err, "could not open the store")
	t.Cleanup(func() { db.Close() })
	return db
}

// Writes n newer versions of the collection directly to the collections bucket, since
// modifying a collection is not implemented yet, and returns the latest version. Each
// version's flags are its number so that the versions can be told apart.
func putVersions(t *testing.T, db *store.Store, collectionID ulid.ULID, n int) (latest *metadata.Collection) {
	t.Helper()
	versions := storedVersions(t, db, collectionID)
	require.NotEmpty(t, versions, "expected the collection to have a stored version")
	latest = versions[len(versions)-1]

	err := db.DB().Update(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(store.SystemCollections[:])
		for i := 1; i <= n; i++ {
			next := *latest
			next.Version = &metadata.Version{
				Scalar:  testPID.Next(&latest.Version.Scalar),
				Region:  testRegion,
				Parent:  &latest.Version.Scalar,
				Created: latest.Created,
			}
			next.Flags = uint8(i)

			data, err := object.MarshalSystem(&next)
			require.NoError(t, err, "could not marshal collection version %d", i)
			require.NoError(t, bucket.Put(keys.New(next.ID, &next.Version.Scalar), data), "could not store collection version %d", i)
			latest = &next
		}
		return nil
	})
	require.NoError(t, err, "could not write the collection versions")
	return latest
}

// Returns every stored version of the collection in version order.
func storedVersions(t *testing.T, db *store.Store, collectionID ulid.ULID) (versions []*metadata.Collection) {
	t.Helper()
	prefix := keys.New(collectionID, nil).ObjectPrefix()

	err := db.DB().View(func(tx *bbolt.Tx) error {
		cursor := tx.Bucket(store.SystemCollections[:]).Cursor()
		for key, data := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, data = cursor.Next() {
			c := &metadata.Collection{}
			require.NoError(t, object.UnmarshalSystem(object.Object(data), c), "could not unmarshal a stored collection version")
			versions = append(versions, c)
		}
		return nil
	})
	require.NoError(t, err, "could not read the collection versions")
	return versions
}
