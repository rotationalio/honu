package store_test

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"
	"time"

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

// Regression: the PID and region were process globals, so two replicas could not run
// in one process, which the replication tests need. Each store must stamp the versions
// it writes with its own PID and region, even while other stores are open.
func TestReplicaIdentity(t *testing.T) {
	replicas := []struct {
		name   string
		pid    lamport.PID
		region region.Region
	}{
		{"alpha", 8, region.DEVELOPMENT},
		{"bravo", 42, region.GCP_US_EAST_1B},
		{"charlie", 7, region.LKE_US_EAST_1A},
	}

	// Every store is opened before any are written to, so that a store that picked
	// up the identity of the most recently opened store would be caught.
	stores := make([]*store.Store, len(replicas))
	for i, r := range replicas {
		stores[i] = openStore(t, r.pid, r.region)
	}

	// The same collection is created in every store, as replicas that create a
	// collection independently would, before any of the collections are dropped.
	ids := make([]ulid.ULID, len(replicas))
	for i, r := range replicas {
		info := &metadata.Collection{Name: "ducks"}
		require.NoError(t, stores[i].New(info), "could not create the collection in replica %s", r.name)
		ids[i] = info.ID
	}

	// Replicas derive the collection ID from the name, so they agree on it.
	for i, r := range replicas {
		require.Equal(t, store.CollectionID("ducks"), ids[i], "expected replica %s to derive the collection ID from its name", r.name)
	}

	for i, r := range replicas {
		t.Run(r.name, func(t *testing.T) {
			db := stores[i]

			// The identity is checked on the versions read back from disk.
			versions := storedVersions(t, db, ids[i])
			require.Len(t, versions, 1, "expected replica %s to store one version of the collection", r.name)
			require.Equal(t, uint32(r.pid), versions[0].Version.Scalar.PID, "expected replica %s to stamp the collection with its own PID", r.name)
			require.Equal(t, r.region, versions[0].Version.Region, "expected replica %s to stamp the collection with its own region", r.name)

			require.NoError(t, db.Drop(ids[i]), "could not drop the collection in replica %s", r.name)
			versions = storedVersions(t, db, ids[i])
			require.Len(t, versions, 1, "expected only the tombstone to remain in replica %s", r.name)
			require.True(t, versions[0].IsTombstone(), "expected the remaining version in replica %s to be a tombstone", r.name)
			require.Equal(t, uint32(r.pid), versions[0].Version.Scalar.PID, "expected replica %s to stamp the tombstone with its own PID", r.name)
			require.Equal(t, r.region, versions[0].Version.Region, "expected replica %s to stamp the tombstone with its own region", r.name)
		})
	}
}

// Regression: Store.Has and Tx.Collection searched with the bare collection ID, but
// stored keys start with the key version byte, so Has never found a collection and
// Tx.Collection returned ErrRepairCollection for a valid one. Tx.Collection also read
// the first version of the collection instead of the latest. Store.Collection returned
// nil without an error. All three lookups must agree: they find the latest version of
// a live collection by name or by ID, and a missing or dropped collection is not found.
func TestCollectionLookups(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	// Give ducks three versions so that the lookups must find the latest one.
	latest := putVersions(t, db, ducks.ID, 2)

	// Geese is dropped so that a dropped collection can be looked up.
	geese := &metadata.Collection{Name: "geese"}
	require.NoError(t, db.New(geese), "could not create the geese collection")
	require.NoError(t, db.Drop(geese.ID), "could not drop the geese collection")

	tests := []struct {
		name       string
		identifier any
		err        error // nil if the lookup finds the latest version of ducks
	}{
		{"by name", "ducks", nil},
		{"by ID", ducks.ID, nil},
		{"unknown name", "swans", errors.ErrNoCollection},
		{"unknown ID", ulid.MakeSecure(), errors.ErrNoCollection},
		{"dropped by name", "geese", errors.ErrNoCollection},
		{"dropped by ID", geese.ID, errors.ErrNoCollection},
		{"system ID", store.SystemCollections, errors.ErrCollectionIdentifier},
		{"zero ID", ulid.Zero, errors.ErrCollectionIdentifier},
		{"unsupported type", 42, errors.ErrCollectionIdentifier},
		{"invalid name", "two words", errors.ErrNameChar},
	}

	// requireLatestDucks checks that a lookup returned the latest version of ducks.
	requireLatestDucks := func(t *testing.T, c *metadata.Collection) {
		t.Helper()
		require.Equal(t, ducks.ID, c.ID, "expected the lookup to return the requested collection")
		require.Equal(t, latest.Version.Scalar, c.Version.Scalar, "expected the lookup to return the latest version of the collection")
		require.Equal(t, latest.Flags, c.Flags, "expected the metadata of the latest version, not the first")
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("Has", func(t *testing.T) {
				exists, err := db.Has(tc.identifier)
				if tc.err != nil && !errors.Is(tc.err, errors.ErrNoCollection) {
					require.ErrorIs(t, err, tc.err, "expected Has to reject the identifier")
					return
				}

				// Has reports a missing or dropped collection as false, not as an error.
				require.NoError(t, err, "expected Has to look up the collection without error")
				require.Equal(t, tc.err == nil, exists, "expected Has to report whether the collection exists")
			})

			t.Run("Collection", func(t *testing.T) {
				c, err := db.Collection(tc.identifier)
				if tc.err != nil {
					require.ErrorIs(t, err, tc.err, "expected Collection to fail with the expected error")
					require.Nil(t, c, "expected no collection to be returned when the lookup fails")
					return
				}

				require.NoError(t, err, "expected Collection to find the collection")
				requireLatestDucks(t, c)
			})

			t.Run("TxCollection", func(t *testing.T) {
				tx, err := db.Begin(&store.TxOptions{ReadOnly: true})
				require.NoError(t, err, "could not begin a read-only transaction")
				defer tx.Rollback()

				c, err := tx.Collection(tc.identifier)
				if tc.err != nil {
					require.ErrorIs(t, err, tc.err, "expected Tx.Collection to fail with the expected error")
					require.Nil(t, c, "expected no collection to be returned when the lookup fails")
					return
				}

				require.NoError(t, err, "expected the transaction to open the collection")
				requireLatestDucks(t, &c.Collection)

				// A second open in the same transaction returns the cached collection.
				again, err := tx.Collection(tc.identifier)
				require.NoError(t, err, "expected the transaction to open the collection again")
				require.Same(t, c, again, "expected the second open to return the cached collection")
			})
		})
	}
}

// A collection that was dropped can be created again with the same name. The derived
// ID is the same, so the new collection must be written as the next version after the
// tombstone; a replica that receives both versions then keeps the creation, which is
// the later write.
func TestRecreateCollection(t *testing.T) {
	db := openCollectionsStore(t)

	first := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(first), "could not create the ducks collection")
	require.Equal(t, store.CollectionID("ducks"), first.ID, "expected the collection ID to be derived from its name")
	require.Nil(t, first.Version.Parent, "expected the first version of a new collection to have no parent")

	// A live collection cannot be created again.
	again := &metadata.Collection{Name: "ducks"}
	require.ErrorIs(t, db.New(again), errors.ErrCollectionExists, "expected creating an existing collection to fail")

	require.NoError(t, db.Drop("ducks"), "could not drop the ducks collection")
	tombstone := storedVersions(t, db, first.ID)[0]
	require.True(t, tombstone.IsTombstone(), "expected the dropped collection to leave a tombstone")

	second := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(second), "expected a dropped collection to be created again")
	require.Equal(t, first.ID, second.ID, "expected the recreated collection to derive the same ID")
	require.NotNil(t, second.Version.Parent, "expected the recreated collection to follow the tombstone")
	require.Equal(t, tombstone.Version.Scalar, *second.Version.Parent, "expected the parent of the recreated collection to be the tombstone")
	require.True(t, second.Version.Scalar.After(&tombstone.Version.Scalar), "expected the recreated collection to be a later version than the tombstone")

	// The tombstone and the new version are stored, and the new version is the latest.
	versions := storedVersions(t, db, first.ID)
	require.Len(t, versions, 2, "expected the tombstone and the recreated collection to be stored")
	require.Equal(t, second.Version.Scalar, versions[1].Version.Scalar, "expected the recreated collection to be the latest version")

	exists, err := db.Has("ducks")
	require.NoError(t, err, "could not check whether the recreated collection exists")
	require.True(t, exists, "expected the recreated collection to exist")

	c, err := db.Collection("ducks")
	require.NoError(t, err, "could not look up the recreated collection")
	require.False(t, c.IsTombstone(), "expected the lookup to return the recreated collection, not the tombstone")

	// The collection bucket was deleted by the drop and must be created again.
	tx, err := db.Begin(&store.TxOptions{ReadOnly: true})
	require.NoError(t, err, "could not begin a read-only transaction")
	defer tx.Rollback()
	_, err = tx.Collection("ducks")
	require.NoError(t, err, "expected the recreated collection to have a bucket for its objects")
}

// Two names can derive the same ID if their hashes collide. A lookup by one name must
// not return the collection with the other name, and the second name cannot be created
// while the first exists. A real collision is impractical to find, so the test stores a
// collection under the ID derived from another name.
func TestCollectionNameCollision(t *testing.T) {
	db := openCollectionsStore(t)

	// Store "herons" under the ID derived from "swans", as a hash collision would.
	collisionID := store.CollectionID("swans")
	herons := &metadata.Collection{
		ID:   collisionID,
		Name: "herons",
		Version: &metadata.Version{
			Scalar:  testPID.Next(nil),
			Region:  testRegion,
			Created: time.Now(),
		},
	}

	err := db.DB().Update(func(tx *bbolt.Tx) error {
		data, err := object.MarshalSystem(herons)
		require.NoError(t, err, "could not marshal the colliding collection")
		require.NoError(t, tx.Bucket(store.SystemCollections[:]).Put(keys.New(collisionID, &herons.Version.Scalar), data), "could not store the colliding collection")
		_, err = tx.CreateBucket(collisionID[:])
		require.NoError(t, err, "could not create the bucket of the colliding collection")
		return nil
	})
	require.NoError(t, err, "could not write the colliding collection")

	exists, err := db.Has("swans")
	require.NoError(t, err, "could not check whether swans exists")
	require.False(t, exists, "expected swans not to exist when another name has its ID")

	_, err = db.Collection("swans")
	require.ErrorIs(t, err, errors.ErrNoCollection, "expected a lookup by name not to return a collection with another name")

	c, err := db.Collection(collisionID)
	require.NoError(t, err, "expected a lookup by ID to return the stored collection")
	require.Equal(t, "herons", c.Name, "expected a lookup by ID to return the collection stored under the ID")

	// Within a transaction, the name is checked whether or not the collection is cached.
	tx, err := db.Begin(&store.TxOptions{ReadOnly: true})
	require.NoError(t, err, "could not begin a read-only transaction")
	defer tx.Rollback()

	_, err = tx.Collection("swans")
	require.ErrorIs(t, err, errors.ErrNoCollection, "expected the transaction not to open a collection with another name")
	_, err = tx.Collection(collisionID)
	require.NoError(t, err, "expected the transaction to open the stored collection by ID")
	_, err = tx.Collection("swans")
	require.ErrorIs(t, err, errors.ErrNoCollection, "expected the transaction not to return a cached collection with another name")

	require.ErrorIs(t, db.New(&metadata.Collection{Name: "swans"}), errors.ErrCollectionExists, "expected a colliding name not to be created while the other collection exists")
	require.ErrorIs(t, db.Drop("swans"), errors.ErrNoCollection, "expected dropping by a colliding name not to drop the other collection")
}

// Collection IDs are derived from names, so the store keeps no name index. The system
// collections bucket must hold only collection versions: no nested bucket is created
// when the store is initialized, and creating or dropping a collection writes none.
func TestNoCollectionNameIndex(t *testing.T) {
	db := openCollectionsStore(t)

	requireNoNestedBuckets := func(t *testing.T, step string) {
		t.Helper()
		err := db.DB().View(func(tx *bbolt.Tx) error {
			cursor := tx.Bucket(store.SystemCollections[:]).Cursor()
			for key, data := cursor.First(); key != nil; key, data = cursor.Next() {
				require.NotNil(t, data, "expected no nested bucket in the collections bucket after %s, found %x", step, key)
				require.NoError(t, keys.Key(key).Check(), "expected only collection version keys in the collections bucket after %s", step)
			}
			return nil
		})
		require.NoError(t, err, "could not read the collections bucket after %s", step)
	}

	requireNoNestedBuckets(t, "initialization")
	require.NoError(t, db.New(&metadata.Collection{Name: "ducks"}), "could not create the ducks collection")
	requireNoNestedBuckets(t, "create")
	require.NoError(t, db.Drop("ducks"), "could not drop the ducks collection")
	requireNoNestedBuckets(t, "drop")
}

// Modify writes a new version of a collection whose parent is the current version. The
// store manages the ID, name, version, timestamps, and indexes, and names are immutable
// because the ID is derived from the name.
func TestModifyCollection(t *testing.T) {
	db := openCollectionsStore(t)

	owner := ulid.MakeSecure()
	tests := []struct {
		name     string
		identify func(c *metadata.Collection) *metadata.Collection // the info passed to Modify
	}{
		{"by ID", func(c *metadata.Collection) *metadata.Collection {
			return &metadata.Collection{ID: c.ID}
		}},
		{"by name", func(c *metadata.Collection) *metadata.Collection {
			return &metadata.Collection{Name: c.Name}
		}},
		{"by ID and name", func(c *metadata.Collection) *metadata.Collection {
			return &metadata.Collection{ID: c.ID, Name: c.Name}
		}},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			orig := &metadata.Collection{Name: fmt.Sprintf("ducks_%d", i)}
			require.NoError(t, db.New(orig), "could not create the collection to modify")

			// Set the fields the caller may change, and the fields the store manages to
			// values that must be overridden.
			info := tc.identify(orig)
			info.Owner = owner
			info.Flags = 7
			info.Version = &metadata.Version{Scalar: lamport.Scalar{PID: 99, VID: 99}}
			info.Indexes = []*metadata.Index{{ID: ulid.MakeSecure(), Name: "ignored"}}
			info.Created = time.Time{}

			require.NoError(t, db.Modify(info), "expected the collection to be modified")
			require.Equal(t, orig.ID, info.ID, "expected the modified collection to keep its ID")
			require.Equal(t, orig.Name, info.Name, "expected the modified collection to keep its name")
			require.Equal(t, owner, info.Owner, "expected the owner to be modified")
			require.Equal(t, uint8(7), info.Flags, "expected the flags to be modified")
			require.Empty(t, info.Indexes, "expected the indexes in the request to be ignored")
			require.True(t, orig.Created.Equal(info.Created), "expected the creation time to be kept")
			require.True(t, info.Modified.After(orig.Modified), "expected the modification time to be updated")

			// The new version follows the original version and is stamped by this store.
			require.NotNil(t, info.Version.Parent, "expected the new version to have a parent")
			require.Equal(t, orig.Version.Scalar, *info.Version.Parent, "expected the parent of the new version to be the original version")
			require.True(t, info.Version.Scalar.After(&orig.Version.Scalar), "expected the new version to be later than the original version")
			require.Equal(t, uint32(testPID), info.Version.Scalar.PID, "expected the new version to be stamped with the store's PID")
			require.Equal(t, testRegion, info.Version.Region, "expected the new version to be stamped with the store's region")

			// Both versions are stored and a lookup returns the new version.
			versions := storedVersions(t, db, orig.ID)
			require.Len(t, versions, 2, "expected the original and the modified versions to be stored")
			require.Equal(t, orig.Version.Scalar, versions[0].Version.Scalar, "expected the original version to be kept")

			c, err := db.Collection(orig.ID)
			require.NoError(t, err, "could not look up the modified collection")
			require.Equal(t, info.Version.Scalar, c.Version.Scalar, "expected a lookup to return the modified version")
			require.Equal(t, uint8(7), c.Flags, "expected a lookup to return the modified flags")
		})
	}

	t.Run("Errors", func(t *testing.T) {
		geese := &metadata.Collection{Name: "geese"}
		require.NoError(t, db.New(geese), "could not create the geese collection")

		swans := &metadata.Collection{Name: "swans"}
		require.NoError(t, db.New(swans), "could not create the swans collection")
		require.NoError(t, db.Drop(swans.ID), "could not drop the swans collection")

		tests := []struct {
			name string
			info *metadata.Collection
			err  error
		}{
			{"rename", &metadata.Collection{ID: geese.ID, Name: "herons"}, errors.ErrNameImmutable},
			{"unknown name", &metadata.Collection{Name: "herons"}, errors.ErrNoCollection},
			{"unknown ID", &metadata.Collection{ID: ulid.MakeSecure()}, errors.ErrNoCollection},
			{"dropped by name", &metadata.Collection{Name: "swans"}, errors.ErrNoCollection},
			{"dropped by ID", &metadata.Collection{ID: swans.ID}, errors.ErrNoCollection},
			{"system ID", &metadata.Collection{ID: store.SystemCollections}, errors.ErrCollectionIdentifier},
			{"no identifier", &metadata.Collection{}, errors.ErrCollectionIdentifier},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				require.ErrorIs(t, db.Modify(tc.info), tc.err, "expected Modify to fail with the expected error")
			})
		}

		// A failed modify writes nothing.
		require.Len(t, storedVersions(t, db, geese.ID), 1, "expected a rejected rename not to write a version")
		c, err := db.Collection("geese")
		require.NoError(t, err, "expected geese to be found by its original name after a rejected rename")
		require.Equal(t, geese.Version.Scalar, c.Version.Scalar, "expected geese to keep its original version after a rejected rename")
	})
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
	return openStore(t, testPID, testRegion)
}

// Opens a writable store with the given identity in its own temporary directory, so
// that a test can open several stores at once. The store is closed when the test ends.
func openStore(t *testing.T, pid lamport.PID, rgn region.Region) *store.Store {
	t.Helper()
	conf := config.Config{
		PID:    uint32(pid),
		Region: rgn,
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

// Writes n newer versions of the collection directly to the collections bucket, so
// that the lookup tests do not depend on Modify, and returns the latest version. Each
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

// A collection opened in a read-only transaction must reject every write, both when
// the store is writable and when the store itself is read-only (which only allows
// read-only transactions). A write transaction on the same store must not be rejected,
// so the read-only flag belongs to the transaction and not to the collection.
func TestReadOnlyCollectionWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "honu-test.db")
	conf := config.Config{
		PID:    uint32(testPID),
		Region: testRegion,
		Store:  config.StoreConfig{DataPath: path},
	}

	// Create a collection to write to, then close the store so that it can be opened
	// again in read-only mode.
	db, err := store.Open(&conf)
	require.NoError(t, err, "could not open the writable store")
	require.NoError(t, db.New(&metadata.Collection{Name: "ducks"}), "could not create the ducks collection")

	// Writes are attempted on objects that do not exist, so that only the read-only
	// check can produce ErrReadOnlyTx.
	writes := []struct {
		name  string
		write func(c *store.Collection) error
	}{
		{
			name:  "create",
			write: func(c *store.Collection) error { return c.Create(&metadata.Metadata{}, []byte("quack")) },
		},
		{
			name: "update",
			write: func(c *store.Collection) error {
				return c.Update(&metadata.Metadata{ObjectID: ulid.MakeSecure()}, []byte("quack"), nil)
			},
		},
		{
			name:  "delete",
			write: func(c *store.Collection) error { return c.Delete(ulid.MakeSecure()) },
		},
	}

	// Runs every write against a collection opened in a read-only transaction.
	rejectsWrites := func(t *testing.T, db *store.Store) {
		tx, err := db.Begin(&store.TxOptions{ReadOnly: true})
		require.NoError(t, err, "could not begin a read-only transaction")
		defer tx.Rollback()

		c, err := tx.Collection("ducks")
		require.NoError(t, err, "could not open the ducks collection in a read-only transaction")

		for _, tc := range writes {
			t.Run(tc.name, func(t *testing.T) {
				err := tc.write(c)
				require.ErrorIs(t, err, errors.ErrReadOnlyTx, "expected %s to be rejected in a read-only transaction", tc.name)
			})
		}
	}

	t.Run("ReadOnlyTx", func(t *testing.T) {
		rejectsWrites(t, db)
	})

	t.Run("WritableTx", func(t *testing.T) {
		tx, err := db.Begin(nil)
		require.NoError(t, err, "could not begin a write transaction")
		defer tx.Rollback()

		c, err := tx.Collection("ducks")
		require.NoError(t, err, "could not open the ducks collection in a write transaction")

		err = c.Create(&metadata.Metadata{}, []byte("quack"))
		require.NotErrorIs(t, err, errors.ErrReadOnlyTx, "expected create not to be rejected in a write transaction")
	})

	require.NoError(t, db.Close(), "could not close the writable store")

	t.Run("ReadOnlyStore", func(t *testing.T) {
		roconf := conf
		roconf.Store.ReadOnly = true

		rodb, err := store.Open(&roconf)
		require.NoError(t, err, "could not open the store in read-only mode")
		defer rodb.Close()

		_, err = rodb.Begin(nil)
		require.ErrorIs(t, err, errors.ErrReadOnlyDB, "expected a read-only store to refuse a write transaction")

		rejectsWrites(t, rodb)
	})
}

// Regression test: Collection.Has and Exists seeked to the raw object ID while keys
// started with the key version byte, so they never found a stored object, and Exists
// read the oldest version of the object instead of the latest. The versions here are
// written directly to the collection bucket so that the test does not depend on the
// write methods. Object IDs that end in 0xff and neighboring object IDs check that
// the latest version lookup does not read the versions of another object.
func TestCollectionHasExists(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	// Returns an object ID that is the same for every object except its last two bytes.
	oid := func(a, b byte) ulid.ULID {
		return ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, a, b}
	}

	var (
		live         = oid(0x10, 0x10) // a single live version
		deleted      = oid(0x10, 0x20) // a live version followed by a tombstone
		updated      = oid(0x10, 0x30) // three live versions
		recreated    = oid(0x10, 0x40) // a live version, a tombstone, then a live version
		empty        = oid(0x10, 0x50) // a live version with an empty document
		tail         = oid(0x20, 0xff) // a live version; the next object ID needs a carry
		afterTail    = oid(0x21, 0x00) // a live version followed by a tombstone
		missingTail  = oid(0x30, 0xff) // no versions; the next object ID has a version
		afterMissing = oid(0x31, 0x00) // a live version
		bucketOnly   = oid(0x40, 0x00) // no versions; a nested bucket has the object ID
		maxID        = ulid.ULID{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	)

	// The versions of each object in version order; true is a tombstone.
	objects := map[ulid.ULID][]bool{
		live:         {false},
		deleted:      {false, true},
		updated:      {false, false, false},
		recreated:    {false, true, false},
		empty:        {false},
		tail:         {false},
		afterTail:    {false, true},
		afterMissing: {false},
		maxID:        {false, true},
	}

	err := db.DB().Update(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(ducks.ID[:])
		for id, versions := range objects {
			var parent *lamport.Scalar
			for _, tombstone := range versions {
				scalar := testPID.Next(parent)
				meta := &metadata.Metadata{
					ObjectID:     id,
					CollectionID: ducks.ID,
					Version: &metadata.Version{
						Scalar:    scalar,
						Region:    testRegion,
						Parent:    parent,
						Tombstone: tombstone,
						Created:   time.Now(),
					},
				}

				var data []byte
				if !tombstone && id != empty {
					data = []byte(`{"color":"green"}`)
				}

				obj, err := object.Marshal(meta, data)
				require.NoError(t, err, "could not marshal an object version")
				require.NoError(t, bucket.Put(keys.New(id, &scalar), obj), "could not store an object version")
				parent = &scalar
			}
		}

		// A nested bucket (like an index) whose key is an object ID is not an object.
		_, err := bucket.CreateBucket(bucketOnly[:])
		return err
	})
	require.NoError(t, err, "could not write the object versions")

	tests := []struct {
		name   string
		id     ulid.ULID
		has    bool
		exists bool
	}{
		{name: "Live", id: live, has: true, exists: true},
		{name: "Deleted", id: deleted, has: true, exists: false},
		{name: "Updated", id: updated, has: true, exists: true},
		{name: "Recreated", id: recreated, has: true, exists: true},
		{name: "EmptyDocument", id: empty, has: true, exists: true},
		{name: "Missing", id: ulid.MakeSecure(), has: false, exists: false},
		{name: "BeforeLive", id: oid(0x10, 0x0f), has: false, exists: false},
		{name: "AfterLive", id: oid(0x10, 0x11), has: false, exists: false},
		{name: "Tail", id: tail, has: true, exists: true},
		{name: "AfterTail", id: afterTail, has: true, exists: false},
		{name: "MissingTail", id: missingTail, has: false, exists: false},
		{name: "BucketOnly", id: bucketOnly, has: false, exists: false},
		{name: "MaxID", id: maxID, has: true, exists: false},
	}

	tx, err := db.Begin(&store.TxOptions{ReadOnly: true})
	require.NoError(t, err, "could not begin a read-only transaction")
	defer tx.Rollback()

	c, err := tx.Collection(ducks.ID)
	require.NoError(t, err, "could not open the ducks collection")

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.has, c.Has(tc.id), "expected Has to report whether any version of the object is stored")
			require.Equal(t, tc.exists, c.Exists(tc.id), "expected Exists to report whether the latest version of the object is not a tombstone")
		})
	}
}
