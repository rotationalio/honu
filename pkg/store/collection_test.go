package store_test

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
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
	"go.rtnl.ai/honu/pkg/store/options"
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

// Collection and index names are case-insensitive: they are stored in their canonical
// form, and every lookup by name finds them in any case.
func TestCanonicalNames(t *testing.T) {
	db := openCollectionsStore(t)

	reef := &metadata.Collection{Name: "Reef", Indexes: []*metadata.Index{
		{Name: "Tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}},
	}}
	require.NoError(t, db.New(reef), "could not create the collection")
	require.Equal(t, "reef", reef.Name, "expected the collection to be stored with its canonical name")
	require.Equal(t, store.CollectionID("reef"), reef.ID, "expected the ID to be derived from the canonical name")
	require.Equal(t, "tag", reef.Indexes[0].Name, "expected the declared index to be stored with its canonical name")
	require.Equal(t, store.IndexID(reef.ID, "tag"), reef.Indexes[0].ID, "expected the index ID to be derived from the canonical name")

	t.Run("Lookup", func(t *testing.T) {
		for _, name := range []string{"reef", "Reef", "REEF"} {
			c, err := db.Collection(name)
			require.NoError(t, err, "expected the collection to be found by %q", name)
			require.Equal(t, "reef", c.Name, "expected the lookup by %q to return the canonical name", name)

			exists, err := db.Has(name)
			require.NoError(t, err, "could not check for the collection by %q", name)
			require.True(t, exists, "expected the collection to exist by %q", name)
		}
	})

	t.Run("CreateExisting", func(t *testing.T) {
		require.ErrorIs(t, db.New(&metadata.Collection{Name: "REEF"}), errors.ErrCollectionExists, "expected a name in another case to be the existing collection")
	})

	t.Run("ModifySameName", func(t *testing.T) {
		require.NoError(t, db.Modify(&metadata.Collection{ID: reef.ID, Name: "REEF", Flags: 1}), "expected a name in another case not to be a rename")
		c, err := db.Collection(reef.ID)
		require.NoError(t, err, "could not look up the modified collection")
		require.Equal(t, "reef", c.Name, "expected the modified collection to keep its canonical name")
	})

	t.Run("Indexes", func(t *testing.T) {
		country := &metadata.Index{Name: "Country", Type: metadata.INDEX, Field: &metadata.Field{Name: "country", Type: metadata.StringField}}
		require.NoError(t, db.CreateIndex("REEF", country), "could not create the index")
		require.Equal(t, "country", country.Name, "expected the index to be stored with its canonical name")
		require.Equal(t, store.IndexID(reef.ID, "country"), country.ID, "expected the index ID to be derived from the canonical name")

		duplicate := &metadata.Index{Name: "COUNTRY", Type: metadata.INDEX, Field: &metadata.Field{Name: "country", Type: metadata.StringField}}
		require.ErrorIs(t, db.CreateIndex(reef.ID, duplicate), errors.ErrDuplicateIndex, "expected an index name in another case to be the existing index")

		create(t, db, reef.ID, oid(1), `{"tag": "a", "country": "MX"}`)
		for _, name := range []string{"country", "Country", "COUNTRY"} {
			require.Equal(t, ids(oid(1)), lookup(t, db, reef.ID, name, "MX"), "expected the index to be found by %q", name)
		}

		require.NoError(t, db.UpdateIndex("reef", "COUNTRY", &metadata.Index{Name: "Country"}), "expected an index name in another case not to be a rename")
		require.NoError(t, db.DropIndex("Reef", "TAG"), "expected the index to be dropped by its name in another case")

		info, err := db.Collection(reef.ID)
		require.NoError(t, err, "could not look up the collection")
		require.Len(t, info.Indexes, 1, "expected only the country index to remain")
		require.Equal(t, "country", info.Indexes[0].Name, "expected the remaining index to be country")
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
			DataDir:  t.TempDir(),
			ReadOnly: false,
		},
	}

	db, err := store.Open(&conf, filepath.Join(conf.Store.DataDir, "honu-test.db"))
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
		Store:  config.StoreConfig{DataDir: filepath.Dir(path)},
	}

	// Create a collection to write to, then close the store so that it can be opened
	// again in read-only mode.
	db, err := store.Open(&conf, path)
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
		{
			name: "restore",
			write: func(c *store.Collection) error {
				_, err := c.Restore(ulid.MakeSecure(), lamport.Scalar{PID: 1, VID: 1})
				return err
			},
		},
		{
			name:  "destroy",
			write: func(c *store.Collection) error { return c.Destroy(ulid.MakeSecure()) },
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

		rodb, err := store.Open(&roconf, path)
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
		destroyed    = oid(0x50, 0x00) // two live versions, then destroyed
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
		destroyed:    {false, false},
		maxID:        {false, true},
	}

	for id, versions := range objects {
		data := []byte(`{"color":"green"}`)
		if id == empty {
			data = []byte{}
		}
		putObjectVersions(t, db, ducks.ID, id, data, versions...)
	}

	// A nested bucket (like an index) whose key is an object ID is not an object.
	err := db.DB().Update(func(tx *bbolt.Tx) error {
		_, err := tx.Bucket(ducks.ID[:]).CreateBucket(bucketOnly[:])
		return err
	})
	require.NoError(t, err, "could not create a nested bucket in the collection")

	err = writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Destroy(destroyed) })
	require.NoError(t, err, "could not destroy an object for the fixture")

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
		{name: "Destroyed", id: destroyed, has: true, exists: false},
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

			// The transaction methods delegate to the collection and must agree with it.
			has, err := tx.Has(ducks.ID, tc.id)
			require.NoError(t, err, "expected Tx.Has to open the collection")
			require.Equal(t, tc.has, has, "expected Tx.Has to agree with Collection.Has")

			exists, err := tx.Exists(ducks.ID, tc.id)
			require.NoError(t, err, "expected Tx.Exists to open the collection")
			require.Equal(t, tc.exists, exists, "expected Tx.Exists to agree with Collection.Exists")
		})
	}
}

// Tx.Has and Tx.Exists return the errors of opening the collection instead of
// reporting that the object is missing.
func TestTxHasExistsErrors(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	geese := &metadata.Collection{Name: "geese"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")
	require.NoError(t, db.New(geese), "could not create the geese collection")
	require.NoError(t, db.Drop(geese.ID), "could not drop the geese collection")

	id := writeHistory(t, db, ducks.ID, "green")

	tests := []struct {
		name       string
		collection ulid.ULID
		closed     bool
		err        error
	}{
		{name: "MissingCollection", collection: ulid.MakeSecure(), err: errors.ErrNoCollection},
		{name: "DroppedCollection", collection: geese.ID, err: errors.ErrNoCollection},
		{name: "ZeroCollection", collection: ulid.Zero, err: errors.ErrCollectionIdentifier},
		{name: "SystemCollection", collection: store.SystemCollections, err: errors.ErrCollectionIdentifier},
		{name: "ClosedTx", collection: ducks.ID, closed: true, err: errors.ErrTxClosed},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := db.Begin(&store.TxOptions{ReadOnly: true})
			require.NoError(t, err, "could not begin a read-only transaction")
			defer tx.Rollback()

			if tc.closed {
				require.NoError(t, tx.Rollback(), "could not close the transaction")
			}

			has, err := tx.Has(tc.collection, id)
			require.ErrorIs(t, err, tc.err, "expected Tx.Has to return the error of opening the collection")
			require.False(t, has, "expected Tx.Has to be false when it fails")

			exists, err := tx.Exists(tc.collection, id)
			require.ErrorIs(t, err, tc.err, "expected Tx.Exists to return the error of opening the collection")
			require.False(t, exists, "expected Tx.Exists to be false when it fails")
		})
	}
}

func TestCollectionCreate(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	green := []byte(`{"color":"green"}`)

	// A live object and a recreated object that a create must not overwrite.
	existing, recreated := ulid.MakeSecure(), ulid.MakeSecure()
	putObjectVersions(t, db, ducks.ID, existing, green, false)
	putObjectVersions(t, db, ducks.ID, recreated, green, false, true, false)

	// A 16 byte ID chosen by the caller, such as a UUID.
	uuid := ulid.ULID{0x6f, 0x9a, 0x1c, 0x2e, 0x4b, 0x3d, 0x4f, 0x8a, 0x9b, 0x0c, 0x1d, 0x2e, 0x3f, 0x40, 0x51, 0x62}

	t.Run("Created", func(t *testing.T) {
		tests := []struct {
			name string
			id   ulid.ULID
			data []byte
		}{
			{name: "GeneratedID", id: ulid.Zero, data: []byte(`{"color":"mallard"}`)},
			{name: "SuppliedID", id: uuid, data: []byte(`{"color":"teal"}`)},
			{name: "EmptyDocument", id: ulid.Zero, data: []byte{}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				// Fields managed by the store are set to values that must be overridden.
				stale := lamport.Scalar{PID: 99, VID: 42}
				meta := &metadata.Metadata{
					ObjectID:     tc.id,
					CollectionID: ulid.MakeSecure(),
					Version:      &metadata.Version{Scalar: stale, Parent: &stale, Tombstone: true},
					MIME:         "application/json",
				}

				err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Create(meta, tc.data) })
				require.NoError(t, err, "could not create the object")

				if tc.id.IsZero() {
					require.False(t, meta.ObjectID.IsZero(), "expected the store to assign an object ID")
				} else {
					require.Equal(t, tc.id, meta.ObjectID, "expected the supplied object ID to be kept")
				}

				require.Equal(t, ducks.ID, meta.CollectionID, "expected the collection ID to be set by the store")
				require.Equal(t, lamport.Scalar{PID: uint32(testPID), VID: 1}, meta.Version.Scalar, "expected the first version to be stamped with the store's PID")
				require.Equal(t, testRegion, meta.Version.Region, "expected the version to be stamped with the store's region")
				require.Nil(t, meta.Version.Parent, "expected the first version to have no parent")
				require.False(t, meta.Version.Tombstone, "expected a created object not to be a tombstone")
				require.False(t, meta.Version.Created.IsZero(), "expected the version to have a creation time")
				require.True(t, meta.Created.Equal(meta.Version.Created), "expected the object creation time to be the version creation time")
				require.True(t, meta.Modified.Equal(meta.Version.Created), "expected the object modification time to be the version creation time")

				versions := storedObjectVersions(t, db, ducks.ID, meta.ObjectID)
				require.Len(t, versions, 1, "expected exactly one version of the created object to be stored")
				require.Equal(t, meta.Version.Scalar, versions[0].meta.Version.Scalar, "expected the stored version to be the version returned to the caller")
				require.Equal(t, "application/json", versions[0].meta.MIME, "expected caller metadata to be stored")
				require.False(t, versions[0].tombstone, "expected an empty document not to be stored as a tombstone")
				if len(tc.data) == 0 {
					require.Empty(t, versions[0].data, "expected the empty document to be stored")
				} else {
					require.Equal(t, tc.data, versions[0].data, "expected the document to be stored")
				}

				exists := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Exists(meta.ObjectID) })
				require.True(t, exists, "expected the created object to exist")
			})
		}
	})

	t.Run("AlreadyExists", func(t *testing.T) {
		// An object created with the write method rather than written directly.
		created := &metadata.Metadata{}
		err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Create(created, []byte(`{"color":"white"}`)) })
		require.NoError(t, err, "could not create an object to create again")

		tests := []struct {
			name string
			id   ulid.ULID
			n    int
		}{
			{name: "Live", id: existing, n: 1},
			{name: "Recreated", id: recreated, n: 3},
			{name: "Created", id: created.ObjectID, n: 1},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				meta := &metadata.Metadata{ObjectID: tc.id}
				err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Create(meta, []byte(`{"color":"brown"}`)) })
				require.ErrorIs(t, err, errors.ErrAlreadyExists, "expected a create with the ID of a live object to fail")
				require.Len(t, storedObjectVersions(t, db, ducks.ID, tc.id), tc.n, "expected a failed create not to store a version")
			})
		}
	})

	// A create with the ID of a deleted object writes the next version after the
	// tombstone, so that the recreation replicates as newer than the deletion.
	t.Run("Recreated", func(t *testing.T) {
		tests := []struct {
			name       string
			tombstones []bool
		}{
			{name: "Deleted", tombstones: []bool{false, true}},
			{name: "UpdatedThenDeleted", tombstones: []bool{false, false, false, true}},
			{name: "DeletedTwice", tombstones: []bool{false, true, false, true}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := ulid.MakeSecure()
				putObjectVersions(t, db, ducks.ID, id, green, tc.tombstones...)
				prior := storedObjectVersions(t, db, ducks.ID, id)
				tombstone := prior[len(prior)-1].meta.Version.Scalar

				data := []byte(`{"color":"mallard"}`)
				meta := &metadata.Metadata{ObjectID: id, MIME: "application/json"}
				err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Create(meta, data) })
				require.NoError(t, err, "could not recreate the deleted object")

				require.Equal(t, id, meta.ObjectID, "expected the object ID to be kept")
				require.Equal(t, testPID.Next(&tombstone), meta.Version.Scalar, "expected the recreation to be the next version after the tombstone")
				require.Equal(t, &tombstone, meta.Version.Parent, "expected the parent of the recreation to be the tombstone")
				require.False(t, meta.Version.Tombstone, "expected a recreated object not to be a tombstone")
				require.True(t, meta.Created.Equal(meta.Version.Created), "expected the creation time to be the time of the recreation")
				require.True(t, meta.Created.After(prior[0].meta.Created), "expected the recreation to be created after the original object")

				versions := storedObjectVersions(t, db, ducks.ID, id)
				require.Len(t, versions, len(prior)+1, "expected the recreation to add one version")

				// The version history, including the tombstone, is kept.
				for i, p := range prior {
					require.Equal(t, p.meta.Version.Scalar, versions[i].meta.Version.Scalar, "expected earlier version %d to be kept", i)
					require.Equal(t, p.tombstone, versions[i].tombstone, "expected earlier version %d to keep its tombstone flag", i)
				}

				latest := versions[len(versions)-1]
				require.Equal(t, meta.Version.Scalar, latest.meta.Version.Scalar, "expected the stored version to be the version returned to the caller")
				require.Equal(t, data, latest.data, "expected the new document to be stored")

				exists := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Exists(id) })
				require.True(t, exists, "expected the recreated object to exist")
			})
		}
	})
}

func TestCollectionUpdate(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	green := []byte(`{"color":"green"}`)

	// Returns the version with the given version ID stamped with the store's PID.
	vers := func(vid uint64) *lamport.Scalar {
		return &lamport.Scalar{PID: uint32(testPID), VID: vid}
	}

	t.Run("Updated", func(t *testing.T) {
		tests := []struct {
			name     string
			versions int
			expected *lamport.Scalar
			data     []byte
		}{
			{name: "NoExpectedVersion", versions: 1, expected: nil, data: []byte(`{"color":"mallard"}`)},
			{name: "ExpectedVersion", versions: 1, expected: vers(1), data: []byte(`{"color":"teal"}`)},
			{name: "LaterVersion", versions: 3, expected: vers(3), data: []byte(`{"color":"wood"}`)},
			{name: "EmptyDocument", versions: 1, expected: nil, data: []byte{}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := ulid.MakeSecure()
				putObjectVersions(t, db, ducks.ID, id, green, make([]bool, tc.versions)...)
				prior := storedObjectVersions(t, db, ducks.ID, id)

				// Fields managed by the store are set to values that must be overridden.
				stale := lamport.Scalar{PID: 99, VID: 42}
				meta := &metadata.Metadata{
					ObjectID:     id,
					CollectionID: ulid.MakeSecure(),
					Version:      &metadata.Version{Scalar: stale, Parent: &stale, Tombstone: true},
					MIME:         "application/json",
					Created:      time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC),
				}

				err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Update(meta, tc.data, tc.expected) })
				require.NoError(t, err, "could not update the object")

				require.Equal(t, id, meta.ObjectID, "expected the object ID to be kept")
				require.Equal(t, ducks.ID, meta.CollectionID, "expected the collection ID to be set by the store")
				require.Equal(t, *vers(uint64(tc.versions + 1)), meta.Version.Scalar, "expected the next version to be stamped with the store's PID")
				require.Equal(t, vers(uint64(tc.versions)), meta.Version.Parent, "expected the parent to be the previous latest version")
				require.Equal(t, testRegion, meta.Version.Region, "expected the version to be stamped with the store's region")
				require.False(t, meta.Version.Tombstone, "expected an updated object not to be a tombstone")
				require.True(t, meta.Created.Equal(prior[0].meta.Created), "expected the object creation time to be kept from the previous version")
				require.True(t, meta.Modified.Equal(meta.Version.Created), "expected the object modification time to be the version creation time")
				require.True(t, meta.Modified.After(meta.Created), "expected the object to be modified after it was created")

				versions := storedObjectVersions(t, db, ducks.ID, id)
				require.Len(t, versions, tc.versions+1, "expected the update to add one version")

				// Every earlier version is kept as it was.
				for i, p := range prior {
					require.Equal(t, p.meta.Version.Scalar, versions[i].meta.Version.Scalar, "expected earlier version %d to be kept", i)
					require.Equal(t, p.data, versions[i].data, "expected the data of earlier version %d to be kept", i)
				}

				latest := versions[len(versions)-1]
				require.Equal(t, meta.Version.Scalar, latest.meta.Version.Scalar, "expected the stored version to be the version returned to the caller")
				require.Equal(t, "application/json", latest.meta.MIME, "expected caller metadata to be stored")
				require.False(t, latest.tombstone, "expected the updated version not to be a tombstone")
				if len(tc.data) == 0 {
					require.Empty(t, latest.data, "expected the empty document to be stored")
				} else {
					require.Equal(t, tc.data, latest.data, "expected the new document to be stored")
				}

				exists := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Exists(id) })
				require.True(t, exists, "expected the updated object to exist")
			})
		}
	})

	t.Run("Failed", func(t *testing.T) {
		tests := []struct {
			name       string
			tombstones []bool
			expected   *lamport.Scalar
			err        error
		}{
			{name: "Missing", tombstones: nil, expected: nil, err: errors.ErrNotFound},
			{name: "MissingWithExpected", tombstones: nil, expected: vers(1), err: errors.ErrNotFound},
			{name: "Deleted", tombstones: []bool{false, true}, expected: nil, err: errors.ErrNotFound},
			{name: "DeletedWithExpected", tombstones: []bool{false, true}, expected: vers(2), err: errors.ErrNotFound},
			{name: "StaleExpected", tombstones: []bool{false, false}, expected: vers(1), err: errors.ErrVersionConflict},
			{name: "FutureExpected", tombstones: []bool{false}, expected: vers(2), err: errors.ErrVersionConflict},
			{name: "OtherPID", tombstones: []bool{false}, expected: &lamport.Scalar{PID: uint32(testPID) + 1, VID: 1}, err: errors.ErrVersionConflict},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := ulid.MakeSecure()
				if len(tc.tombstones) > 0 {
					putObjectVersions(t, db, ducks.ID, id, green, tc.tombstones...)
				}

				meta := &metadata.Metadata{ObjectID: id}
				err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Update(meta, []byte(`{"color":"brown"}`), tc.expected) })
				require.ErrorIs(t, err, tc.err, "expected the update to fail")
				require.Len(t, storedObjectVersions(t, db, ducks.ID, id), len(tc.tombstones), "expected a failed update not to store a version")
			})
		}
	})
}

func TestCollectionDelete(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	green := []byte(`{"color":"green"}`)

	t.Run("Deleted", func(t *testing.T) {
		tests := []struct {
			name       string
			tombstones []bool
		}{
			{name: "Created", tombstones: []bool{false}},
			{name: "Updated", tombstones: []bool{false, false, false}},
			{name: "Recreated", tombstones: []bool{false, true, false}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := ulid.MakeSecure()
				putObjectVersions(t, db, ducks.ID, id, green, tc.tombstones...)
				prior := storedObjectVersions(t, db, ducks.ID, id)
				previous := prior[len(prior)-1].meta.Version.Scalar

				err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Delete(id) })
				require.NoError(t, err, "could not delete the object")

				versions := storedObjectVersions(t, db, ducks.ID, id)
				require.Len(t, versions, len(prior)+1, "expected the delete to add one version")

				// Every earlier version is kept as it was.
				for i, p := range prior {
					require.Equal(t, p.meta.Version.Scalar, versions[i].meta.Version.Scalar, "expected earlier version %d to be kept", i)
					require.Equal(t, p.data, versions[i].data, "expected the data of earlier version %d to be kept", i)
				}

				tombstone := versions[len(versions)-1]
				require.True(t, tombstone.tombstone, "expected the latest version to be a tombstone")
				require.Empty(t, tombstone.data, "expected the tombstone to have no data")
				require.Equal(t, testPID.Next(&previous), tombstone.meta.Version.Scalar, "expected the tombstone to be the next version stamped with the store's PID")
				require.Equal(t, &previous, tombstone.meta.Version.Parent, "expected the parent of the tombstone to be the previous latest version")
				require.Equal(t, testRegion, tombstone.meta.Version.Region, "expected the tombstone to be stamped with the store's region")
				require.Equal(t, ducks.ID, tombstone.meta.CollectionID, "expected the tombstone to keep the collection ID")
				require.True(t, tombstone.meta.Created.Equal(prior[len(prior)-1].meta.Created), "expected the tombstone to keep the creation time")
				require.True(t, tombstone.meta.Modified.Equal(tombstone.meta.Version.Created), "expected the modification time to be the time of the tombstone")

				has := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Has(id) })
				exists := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Exists(id) })
				require.True(t, has, "expected a deleted object to still have stored versions")
				require.False(t, exists, "expected a deleted object not to exist")
			})
		}
	})

	t.Run("Failed", func(t *testing.T) {
		tests := []struct {
			name       string
			tombstones []bool
		}{
			{name: "Missing", tombstones: nil},
			{name: "Deleted", tombstones: []bool{false, true}},
			{name: "DeletedAfterRecreate", tombstones: []bool{false, true, false, true}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := ulid.MakeSecure()
				if len(tc.tombstones) > 0 {
					putObjectVersions(t, db, ducks.ID, id, green, tc.tombstones...)
				}

				err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Delete(id) })
				require.ErrorIs(t, err, errors.ErrNotFound, "expected deleting a missing or deleted object to fail")
				require.Len(t, storedObjectVersions(t, db, ducks.ID, id), len(tc.tombstones), "expected a failed delete not to store a version")
			})
		}
	})

	// The life of an object using only the write methods: create, update, delete,
	// recreate, and delete again, with the writes that must fail along the way.
	t.Run("Lifecycle", func(t *testing.T) {
		meta := &metadata.Metadata{}
		write := func(w func(c *store.Collection) error) error {
			return writeObject(t, db, ducks.ID, w)
		}

		require.NoError(t, write(func(c *store.Collection) error { return c.Create(meta, green) }), "could not create the object")
		id := meta.ObjectID

		require.NoError(t, write(func(c *store.Collection) error {
			return c.Update(meta, []byte(`{"color":"teal"}`), &meta.Version.Scalar)
		}), "could not update the object")
		require.NoError(t, write(func(c *store.Collection) error { return c.Delete(id) }), "could not delete the object")

		require.ErrorIs(t, write(func(c *store.Collection) error { return c.Delete(id) }), errors.ErrNotFound, "expected a second delete to fail")
		require.ErrorIs(t, write(func(c *store.Collection) error { return c.Update(&metadata.Metadata{ObjectID: id}, green, nil) }), errors.ErrNotFound, "expected an update of a deleted object to fail")

		recreated := &metadata.Metadata{ObjectID: id}
		require.NoError(t, write(func(c *store.Collection) error { return c.Create(recreated, green) }), "could not recreate the deleted object")
		require.Equal(t, uint64(4), recreated.Version.Scalar.VID, "expected the recreation to follow the create, update, and delete")

		require.NoError(t, write(func(c *store.Collection) error { return c.Delete(id) }), "could not delete the recreated object")

		versions := storedObjectVersions(t, db, ducks.ID, id)
		tombstones := make([]bool, 0, len(versions))
		for _, v := range versions {
			tombstones = append(tombstones, v.tombstone)
		}
		require.Equal(t, []bool{false, false, true, false, true}, tombstones, "expected every version of the object to be kept in order")

		for i := 1; i < len(versions); i++ {
			require.Equal(t, &versions[i-1].meta.Version.Scalar, versions[i].meta.Version.Parent, "expected version %d to have the previous version as its parent", i)
		}
	})
}

func TestCollectionRestore(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	// Returns the version with the given version ID stamped with the store's PID.
	vers := func(vid uint64) lamport.Scalar {
		return lamport.Scalar{PID: uint32(testPID), VID: vid}
	}

	// Restores the version of the object in a write transaction.
	restore := func(t *testing.T, id ulid.ULID, version lamport.Scalar) (meta *metadata.Metadata, err error) {
		err = writeObject(t, db, ducks.ID, func(c *store.Collection) (err error) {
			meta, err = c.Restore(id, version)
			return err
		})
		return meta, err
	}

	t.Run("Restored", func(t *testing.T) {
		tests := []struct {
			name    string
			history []string
			version uint64
			deleted bool // true if the latest version before the restore is a tombstone
		}{
			{name: "PreviousVersion", history: []string{"green", "teal"}, version: 1},
			{name: "OldestVersion", history: []string{"green", "teal", "wood", "mallard"}, version: 1},
			{name: "MiddleVersion", history: []string{"green", "teal", "wood", "mallard"}, version: 2},
			{name: "EmptyDocument", history: []string{"", "teal"}, version: 1},
			{name: "AfterDelete", history: []string{"green", "teal", deleteVersion}, version: 2, deleted: true},
			{name: "BeforeRecreate", history: []string{"green", deleteVersion, "teal"}, version: 1},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := writeHistory(t, db, ducks.ID, tc.history...)
				prior := storedObjectVersions(t, db, ducks.ID, id)
				latest := prior[len(prior)-1]
				source := prior[tc.version-1]

				meta, err := restore(t, id, vers(tc.version))
				require.NoError(t, err, "could not restore the version")

				// The new version follows the latest version, not the restored version.
				require.Equal(t, id, meta.ObjectID, "expected the object ID to be kept")
				require.Equal(t, ducks.ID, meta.CollectionID, "expected the collection ID to be set by the store")
				require.Equal(t, testPID.Next(&latest.meta.Version.Scalar), meta.Version.Scalar, "expected the restore to be the next version after the latest version")
				require.Equal(t, &latest.meta.Version.Scalar, meta.Version.Parent, "expected the parent of the restore to be the latest version")
				require.Equal(t, testRegion, meta.Version.Region, "expected the version to be stamped with the store's region")
				require.False(t, meta.Version.Tombstone, "expected a restored version not to be a tombstone")
				require.True(t, meta.Modified.Equal(meta.Version.Created), "expected the modification time to be the time of the restore")

				if tc.deleted {
					require.True(t, meta.Created.Equal(meta.Version.Created), "expected the creation time of a deleted object to be the time of the restore")
				} else {
					require.True(t, meta.Created.Equal(latest.meta.Created), "expected the creation time to be kept from the latest version")
				}

				versions := storedObjectVersions(t, db, ducks.ID, id)
				require.Len(t, versions, len(prior)+1, "expected the restore to add one version")

				for i, p := range prior {
					require.Equal(t, p.meta.Version.Scalar, versions[i].meta.Version.Scalar, "expected earlier version %d to be kept", i)
					require.Equal(t, p.data, versions[i].data, "expected the data of earlier version %d to be kept", i)
				}

				// The data and the caller's metadata are copied from the restored version.
				restored := versions[len(versions)-1]
				require.Equal(t, meta.Version.Scalar, restored.meta.Version.Scalar, "expected the stored version to be the version returned to the caller")
				require.Equal(t, source.data, restored.data, "expected the data of the restored version to be copied")
				require.Equal(t, source.meta.MIME, restored.meta.MIME, "expected the metadata of the restored version to be copied")
				require.False(t, restored.tombstone, "expected the restored version not to be a tombstone")

				exists := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Exists(id) })
				require.True(t, exists, "expected the restored object to exist")
			})
		}
	})

	// Restoring the latest version writes nothing and returns the latest version.
	t.Run("Latest", func(t *testing.T) {
		id := writeHistory(t, db, ducks.ID, "green", "teal")
		prior := storedObjectVersions(t, db, ducks.ID, id)

		meta, err := restore(t, id, vers(2))
		require.NoError(t, err, "expected restoring the latest version not to fail")
		require.Equal(t, vers(2), meta.Version.Scalar, "expected the latest version to be returned")
		require.Equal(t, "application/x-v2", meta.MIME, "expected the metadata of the latest version to be returned")
		require.Len(t, storedObjectVersions(t, db, ducks.ID, id), len(prior), "expected restoring the latest version not to store a version")
	})

	t.Run("Failed", func(t *testing.T) {
		tests := []struct {
			name    string
			history []string
			version lamport.Scalar
			err     error
		}{
			{name: "Missing", history: nil, version: vers(1), err: errors.ErrNotFound},
			{name: "FutureVersion", history: []string{"green", "teal"}, version: vers(3), err: errors.ErrVersionNotFound},
			{name: "OtherPID", history: []string{"green", "teal"}, version: lamport.Scalar{PID: uint32(testPID) + 1, VID: 1}, err: errors.ErrVersionNotFound},
			{name: "ZeroVersion", history: []string{"green", "teal"}, version: lamport.Scalar{}, err: errors.ErrVersionNotFound},
			{name: "Tombstone", history: []string{"green", deleteVersion, "teal"}, version: vers(2), err: errors.ErrRestoreTombstone},
			{name: "LatestTombstone", history: []string{"green", deleteVersion}, version: vers(2), err: errors.ErrRestoreTombstone},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := ulid.MakeSecure()
				if len(tc.history) > 0 {
					id = writeHistory(t, db, ducks.ID, tc.history...)
				}

				_, err := restore(t, id, tc.version)
				require.ErrorIs(t, err, tc.err, "expected the restore to fail")
				require.Len(t, storedObjectVersions(t, db, ducks.ID, id), len(tc.history), "expected a failed restore not to store a version")
			})
		}
	})
}

func TestCollectionDestroy(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	// Returns the version with the given version ID stamped with the store's PID.
	vers := func(vid uint64) lamport.Scalar {
		return lamport.Scalar{PID: uint32(testPID), VID: vid}
	}

	destroy := func(id ulid.ULID) error {
		return writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Destroy(id) })
	}

	// Checks that the only stored version of the object is a destroy marker that
	// follows the latest version before the destroy, and returns the marker.
	requireDestroyed := func(t *testing.T, id ulid.ULID, previous lamport.Scalar) storedObject {
		t.Helper()
		versions := storedObjectVersions(t, db, ducks.ID, id)
		require.Len(t, versions, 1, "expected the destroy to leave only the destroy marker")

		marker := versions[0]
		require.Equal(t, testPID.Next(&previous), marker.meta.Version.Scalar, "expected the marker to be the next version after the latest version")
		require.Equal(t, &previous, marker.meta.Version.Parent, "expected the parent of the marker to be the latest version before the destroy")
		require.Equal(t, testRegion, marker.meta.Version.Region, "expected the marker to be stamped with the store's region")
		require.True(t, marker.tombstone, "expected the marker to be a tombstone")
		require.True(t, marker.meta.Version.Destroyed, "expected the marker to be flagged as destroyed")
		require.Empty(t, marker.data, "expected the marker to have no data")
		require.Equal(t, ducks.ID, marker.meta.CollectionID, "expected the marker to keep the collection ID")
		return marker
	}

	t.Run("Destroyed", func(t *testing.T) {
		tests := []struct {
			name    string
			history []string
		}{
			{name: "Created", history: []string{"green"}},
			{name: "Updated", history: []string{"green", "teal", "wood"}},
			{name: "Deleted", history: []string{"green", deleteVersion}},
			{name: "Recreated", history: []string{"green", deleteVersion, "teal"}},
			{name: "RecreatedThenDeleted", history: []string{"green", deleteVersion, "teal", deleteVersion}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := writeHistory(t, db, ducks.ID, tc.history...)
				prior := storedObjectVersions(t, db, ducks.ID, id)

				require.NoError(t, destroy(id), "could not destroy the object")
				requireDestroyed(t, id, prior[len(prior)-1].meta.Version.Scalar)

				has := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Has(id) })
				exists := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Exists(id) })
				require.True(t, has, "expected a destroyed object to still have its destroy marker stored")
				require.False(t, exists, "expected a destroyed object not to exist")
			})
		}
	})

	t.Run("Failed", func(t *testing.T) {
		tests := []struct {
			name    string
			history []string
			destroy int // the number of times the object is destroyed before the test
		}{
			{name: "Missing", history: nil},
			{name: "Destroyed", history: []string{"green"}, destroy: 1},
			{name: "DeletedThenDestroyed", history: []string{"green", deleteVersion}, destroy: 1},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				id := ulid.MakeSecure()
				if len(tc.history) > 0 {
					id = writeHistory(t, db, ducks.ID, tc.history...)
				}

				for range tc.destroy {
					require.NoError(t, destroy(id), "could not destroy the object before the test")
				}
				prior := storedObjectVersions(t, db, ducks.ID, id)

				require.ErrorIs(t, destroy(id), errors.ErrNotFound, "expected destroying a missing or destroyed object to fail")
				require.Equal(t, prior, storedObjectVersions(t, db, ducks.ID, id), "expected a failed destroy not to change the stored versions")
			})
		}
	})

	// Only the versions of the destroyed object are removed: the versions of objects
	// whose IDs sort next to it and a nested bucket (like an index) whose key is the
	// object ID are kept.
	t.Run("Neighbors", func(t *testing.T) {
		oid := func(b byte) ulid.ULID {
			return ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, b}
		}

		green := []byte(`{"color":"green"}`)
		before, target, after := oid(0x0f), oid(0x10), oid(0x11)
		putObjectVersions(t, db, ducks.ID, before, green, false, false)
		putObjectVersions(t, db, ducks.ID, target, green, false, false, true)
		putObjectVersions(t, db, ducks.ID, after, green, false, false)

		err := db.DB().Update(func(tx *bbolt.Tx) error {
			_, err := tx.Bucket(ducks.ID[:]).CreateBucket(target[:])
			return err
		})
		require.NoError(t, err, "could not create a nested bucket with the object ID as its key")

		require.NoError(t, destroy(target), "could not destroy the object")
		requireDestroyed(t, target, vers(3))

		require.Len(t, storedObjectVersions(t, db, ducks.ID, before), 2, "expected the versions of the object before the destroyed object to be kept")
		require.Len(t, storedObjectVersions(t, db, ducks.ID, after), 2, "expected the versions of the object after the destroyed object to be kept")

		err = db.DB().View(func(tx *bbolt.Tx) error {
			require.NotNil(t, tx.Bucket(ducks.ID[:]).Bucket(target[:]), "expected the nested bucket to be kept")
			return nil
		})
		require.NoError(t, err, "could not read the nested bucket")
	})

	// A create after a destroy writes the next version after the destroy marker, so
	// that the creation replicates as newer than the destroy.
	t.Run("CreateAfterDestroy", func(t *testing.T) {
		id := writeHistory(t, db, ducks.ID, "green", "teal")
		require.NoError(t, destroy(id), "could not destroy the object")
		marker := requireDestroyed(t, id, vers(2)).meta.Version.Scalar

		data := []byte(`{"color":"mallard"}`)
		meta := &metadata.Metadata{ObjectID: id}
		err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Create(meta, data) })
		require.NoError(t, err, "could not create the destroyed object again")

		require.Equal(t, testPID.Next(&marker), meta.Version.Scalar, "expected the creation to be the next version after the destroy marker")
		require.Equal(t, &marker, meta.Version.Parent, "expected the parent of the creation to be the destroy marker")
		require.False(t, meta.Version.Tombstone, "expected the created object not to be a tombstone")
		require.False(t, meta.Version.Destroyed, "expected the created object not to be flagged as destroyed")

		versions := storedObjectVersions(t, db, ducks.ID, id)
		require.Len(t, versions, 2, "expected the destroy marker and the new version to be stored")
		require.True(t, versions[0].meta.IsDestroyed(), "expected the destroy marker to be kept")
		require.Equal(t, data, versions[1].data, "expected the new document to be stored")

		exists := readCollection(t, db, ducks.ID, func(c *store.Collection) bool { return c.Exists(id) })
		require.True(t, exists, "expected the created object to exist")

		// The object can be destroyed again once it has been created again.
		require.NoError(t, destroy(id), "could not destroy the created object")
		requireDestroyed(t, id, meta.Version.Scalar)
	})

	t.Run("RestoreAfterDestroy", func(t *testing.T) {
		id := writeHistory(t, db, ducks.ID, "green", "teal")
		require.NoError(t, destroy(id), "could not destroy the object")

		tests := []struct {
			name    string
			version lamport.Scalar
			err     error
		}{
			{name: "Oldest", version: vers(1), err: errors.ErrVersionNotFound},
			{name: "Latest", version: vers(2), err: errors.ErrVersionNotFound},
			{name: "Marker", version: vers(3), err: errors.ErrRestoreTombstone},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				err := writeObject(t, db, ducks.ID, func(c *store.Collection) error {
					_, err := c.Restore(id, tc.version)
					return err
				})
				require.ErrorIs(t, err, tc.err, "expected restoring a version from before the destroy to fail")
				require.Len(t, storedObjectVersions(t, db, ducks.ID, id), 1, "expected a failed restore not to store a version")
			})
		}
	})
}

func TestCollectionRetrieve(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	// Returns the version with the given version ID stamped with the store's PID.
	vers := func(vid uint64) *lamport.Scalar {
		return &lamport.Scalar{PID: uint32(testPID), VID: vid}
	}

	// Returns the document that writeHistory stores for the color.
	doc := func(color string) []byte {
		return []byte(fmt.Sprintf(`{"color":%q}`, color))
	}

	var (
		updated   = writeHistory(t, db, ducks.ID, "green", "teal", "wood")
		deleted   = writeHistory(t, db, ducks.ID, "green", deleteVersion)
		recreated = writeHistory(t, db, ducks.ID, "green", deleteVersion, "teal")
		empty     = writeHistory(t, db, ducks.ID, "")
		destroyed = writeHistory(t, db, ducks.ID, "green", "teal")
	)

	err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Destroy(destroyed) })
	require.NoError(t, err, "could not destroy an object for the fixture")

	// A nested bucket (like an index) whose key is an object ID is not an object.
	bucketOnly := ulid.MakeSecure()
	err = db.DB().Update(func(tx *bbolt.Tx) error {
		_, err := tx.Bucket(ducks.ID[:]).CreateBucket(bucketOnly[:])
		return err
	})
	require.NoError(t, err, "could not create a nested bucket in the collection")

	t.Run("Found", func(t *testing.T) {
		tests := []struct {
			name      string
			id        ulid.ULID
			version   *lamport.Scalar
			vid       uint64 // the version ID of the version that is returned
			data      []byte
			tombstone bool
			destroyed bool
		}{
			{name: "Latest", id: updated, version: nil, vid: 3, data: doc("wood")},
			{name: "OlderVersion", id: updated, version: vers(1), vid: 1, data: doc("green")},
			{name: "LatestVersion", id: updated, version: vers(3), vid: 3, data: doc("wood")},
			{name: "Recreated", id: recreated, version: nil, vid: 3, data: doc("teal")},
			{name: "BeforeDelete", id: recreated, version: vers(1), vid: 1, data: doc("green")},
			{name: "EmptyDocument", id: empty, version: nil, vid: 1, data: nil},
			{name: "Tombstone", id: deleted, version: vers(2), vid: 2, tombstone: true},
			{name: "RecreatedTombstone", id: recreated, version: vers(2), vid: 2, tombstone: true},
			{name: "DestroyMarker", id: destroyed, version: vers(3), vid: 3, tombstone: true, destroyed: true},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				// The object and metadata are used after the read transaction ends, so
				// that they must not reference database memory.
				obj := readCollection(t, db, ducks.ID, func(c *store.Collection) object.Object {
					obj, err := c.Retrieve(tc.id, tc.version)
					require.NoError(t, err, "could not retrieve the object")
					return obj
				})
				meta := readCollection(t, db, ducks.ID, func(c *store.Collection) *metadata.Metadata {
					meta, err := c.Metadata(tc.id, tc.version)
					require.NoError(t, err, "could not read the object metadata")
					return meta
				})

				objMeta, err := obj.Metadata()
				require.NoError(t, err, "could not decode the metadata of the retrieved object")
				require.Equal(t, objMeta, meta, "expected Metadata to return the same metadata as Retrieve")

				require.Equal(t, tc.id, meta.ObjectID, "expected the version of the requested object")
				require.Equal(t, *vers(tc.vid), meta.Version.Scalar, "expected the requested or latest version")
				require.Equal(t, tc.tombstone, meta.IsTombstone(), "expected the tombstone flag of the version")
				require.Equal(t, tc.destroyed, meta.IsDestroyed(), "expected the destroyed flag of the version")
				if !tc.tombstone {
					require.Equal(t, fmt.Sprintf("application/x-v%d", tc.vid), meta.MIME, "expected the metadata stored with the version")
				}

				data, err := obj.Data()
				require.NoError(t, err, "could not decode the data of the retrieved object")
				require.Equal(t, tc.data, data, "expected the data stored with the version")
			})
		}
	})

	t.Run("Failed", func(t *testing.T) {
		tests := []struct {
			name    string
			id      ulid.ULID
			version *lamport.Scalar
			err     error
		}{
			{name: "Missing", id: ulid.MakeSecure(), version: nil, err: errors.ErrNotFound},
			{name: "MissingWithVersion", id: ulid.MakeSecure(), version: vers(1), err: errors.ErrNotFound},
			{name: "BucketOnly", id: bucketOnly, version: nil, err: errors.ErrNotFound},
			{name: "Deleted", id: deleted, version: nil, err: errors.ErrDeleted},
			{name: "Destroyed", id: destroyed, version: nil, err: errors.ErrDeleted},
			{name: "FutureVersion", id: updated, version: vers(4), err: errors.ErrVersionNotFound},
			{name: "OtherPID", id: updated, version: &lamport.Scalar{PID: uint32(testPID) + 1, VID: 1}, err: errors.ErrVersionNotFound},
			{name: "ZeroVersion", id: updated, version: &lamport.Scalar{}, err: errors.ErrVersionNotFound},
			{name: "BeforeDestroy", id: destroyed, version: vers(1), err: errors.ErrVersionNotFound},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				readCollection(t, db, ducks.ID, func(c *store.Collection) bool {
					obj, err := c.Retrieve(tc.id, tc.version)
					require.ErrorIs(t, err, tc.err, "expected Retrieve to fail")
					require.Nil(t, obj, "expected no object when Retrieve fails")

					meta, err := c.Metadata(tc.id, tc.version)
					require.ErrorIs(t, err, tc.err, "expected Metadata to fail with the same error as Retrieve")
					require.Nil(t, meta, "expected no metadata when Metadata fails")
					return true
				})
			})
		}
	})
}

func TestCollectionList(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	var (
		updated   = writeHistory(t, db, ducks.ID, "green", "teal", "wood")
		deleted   = writeHistory(t, db, ducks.ID, "green", deleteVersion)
		destroyed = writeHistory(t, db, ducks.ID, "green")
		recreated = writeHistory(t, db, ducks.ID, "green", deleteVersion, "teal")
		single    = writeHistory(t, db, ducks.ID, "mallard")
	)

	err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Destroy(destroyed) })
	require.NoError(t, err, "could not destroy an object for the fixture")

	// A nested bucket (like an index) whose key is an object ID is not an object.
	err = db.DB().Update(func(tx *bbolt.Tx) error {
		_, err := tx.Bucket(ducks.ID[:]).CreateBucket(updated[:])
		return err
	})
	require.NoError(t, err, "could not create a nested bucket in the collection")

	// The version ID of the latest version of each object.
	latest := map[ulid.ULID]uint64{updated: 3, deleted: 2, destroyed: 2, recreated: 3, single: 1}

	// Object IDs are random, so the expected listings are sorted by ID. The listings
	// that start at an ID keep only the IDs at or after it.
	sorted := func(ids ...ulid.ULID) []ulid.ULID {
		slices.SortFunc(ids, func(a, b ulid.ULID) int { return bytes.Compare(a[:], b[:]) })
		return ids
	}
	atOrAfter := func(start ulid.ULID, ids []ulid.ULID) (out []ulid.ULID) {
		for _, id := range ids {
			if bytes.Compare(id[:], start[:]) >= 0 {
				out = append(out, id)
			}
		}
		return out
	}

	var (
		liveIDs      = sorted(updated, recreated, single)
		tombstoneIDs = sorted(updated, deleted, recreated, single)
		allIDs       = sorted(updated, deleted, destroyed, recreated, single)
	)

	tests := []struct {
		name     string
		opts     *options.ListOptions
		expected []ulid.ULID
	}{
		{name: "NilOptions", opts: nil, expected: liveIDs},
		{name: "LiveOnly", opts: &options.ListOptions{}, expected: liveIDs},
		{name: "IncludeTombstones", opts: &options.ListOptions{IncludeTombstones: true}, expected: tombstoneIDs},
		{name: "IncludeDestroyed", opts: &options.ListOptions{IncludeDestroyed: true}, expected: allIDs},
		{name: "Start", opts: &options.ListOptions{Start: deleted}, expected: atOrAfter(deleted, liveIDs)},
		{name: "StartIncluded", opts: &options.ListOptions{Start: deleted, IncludeTombstones: true}, expected: atOrAfter(deleted, tombstoneIDs)},
		{name: "StartDestroyed", opts: &options.ListOptions{Start: destroyed, IncludeDestroyed: true}, expected: atOrAfter(destroyed, allIDs)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			listed := readCollection(t, db, ducks.ID, func(c *store.Collection) (listed []ulid.ULID) {
				iter := c.List(tc.opts)
				defer iter.Release()

				for iter.Next() {
					key := iter.Key()
					id := key.ObjectID()
					require.Equal(t, latest[id], key.Version().VID, "expected the latest version of each listed object")

					meta, err := iter.Object().Metadata()
					require.NoError(t, err, "could not decode the metadata of a listed object")
					require.Equal(t, id, meta.ObjectID, "expected the listed object to be stored under its key")
					listed = append(listed, id)
				}
				require.NoError(t, iter.Error(), "expected no error listing the collection")
				return listed
			})
			require.Equal(t, tc.expected, listed, "expected one entry per listed object in object ID order")
		})
	}

	// A listing that begins with Prev moves backward from the start ID.
	t.Run("Reverse", func(t *testing.T) {
		var expected []ulid.ULID
		for i := len(liveIDs) - 1; i >= 0; i-- {
			if bytes.Compare(liveIDs[i][:], recreated[:]) <= 0 {
				expected = append(expected, liveIDs[i])
			}
		}

		listed := readCollection(t, db, ducks.ID, func(c *store.Collection) (listed []ulid.ULID) {
			iter := c.List(&options.ListOptions{Start: recreated})
			defer iter.Release()
			for iter.Prev() {
				listed = append(listed, iter.Key().ObjectID())
			}
			return listed
		})
		require.Equal(t, expected, listed, "expected the live objects at or before the start ID in reverse order")
	})
}

func TestCollectionDigest(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	// An empty collection has an empty digest.
	type entries struct {
		ids      []ulid.ULID
		versions map[ulid.ULID]uint64
	}
	digest := func(t *testing.T) entries {
		t.Helper()
		return readCollection(t, db, ducks.ID, func(c *store.Collection) entries {
			out := entries{versions: make(map[ulid.ULID]uint64)}
			iter := c.Digest()
			defer iter.Release()
			for iter.Next() {
				key := iter.Key()
				out.ids = append(out.ids, key.ObjectID())
				out.versions[key.ObjectID()] = key.Version().VID
			}
			require.NoError(t, iter.Error(), "expected no error reading the digest")
			return out
		})
	}

	require.Empty(t, digest(t).ids, "expected an empty digest for an empty collection")

	var (
		updated   = writeHistory(t, db, ducks.ID, "green", "teal", "wood")
		deleted   = writeHistory(t, db, ducks.ID, "green", deleteVersion)
		destroyed = writeHistory(t, db, ducks.ID, "green")
		recreated = writeHistory(t, db, ducks.ID, "green", deleteVersion, "teal")
		single    = writeHistory(t, db, ducks.ID, "mallard")
	)

	err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Destroy(destroyed) })
	require.NoError(t, err, "could not destroy an object for the fixture")

	// A nested bucket (like an index) whose key is an object ID is not an object.
	err = db.DB().Update(func(tx *bbolt.Tx) error {
		_, err := tx.Bucket(ducks.ID[:]).CreateBucket(updated[:])
		return err
	})
	require.NoError(t, err, "could not create a nested bucket in the collection")

	// The latest version ID of each object, including its tombstone and destroy marker.
	latest := map[ulid.ULID]uint64{updated: 3, deleted: 2, destroyed: 2, recreated: 3, single: 1}
	expected := make([]ulid.ULID, 0, len(latest))
	for id := range latest {
		expected = append(expected, id)
	}
	slices.SortFunc(expected, func(a, b ulid.ULID) int { return bytes.Compare(a[:], b[:]) })

	got := digest(t)
	require.Equal(t, expected, got.ids, "expected every object, tombstones and destroy markers included, in object ID order")
	require.Equal(t, latest, got.versions, "expected the latest version of each object in the digest")
}

func TestCollectionVersions(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	var (
		updated   = writeHistory(t, db, ducks.ID, "green", "teal", "wood")
		deleted   = writeHistory(t, db, ducks.ID, "green", "teal", deleteVersion)
		recreated = writeHistory(t, db, ducks.ID, "green", deleteVersion, "teal")
		destroyed = writeHistory(t, db, ducks.ID, "green", "teal")
		created   = writeHistory(t, db, ducks.ID, "green", "teal", deleteVersion)
	)

	// The destroyed object keeps only its destroy marker; the created object is
	// destroyed and then created again, so it keeps the marker and the later version.
	for _, id := range []ulid.ULID{destroyed, created} {
		err := writeObject(t, db, ducks.ID, func(c *store.Collection) error { return c.Destroy(id) })
		require.NoError(t, err, "could not destroy an object for the fixture")
	}

	err := writeObject(t, db, ducks.ID, func(c *store.Collection) error {
		return c.Create(&metadata.Metadata{ObjectID: created}, []byte(`{"color":"mallard"}`))
	})
	require.NoError(t, err, "could not create the destroyed object again")

	// A version listed by Versions: its version ID and whether it is a tombstone or a
	// destroy marker.
	type version struct {
		vid       uint64
		tombstone bool
		destroyed bool
	}

	tests := []struct {
		name     string
		id       ulid.ULID
		expected []version
	}{
		{name: "Updated", id: updated, expected: []version{{vid: 3}, {vid: 2}, {vid: 1}}},
		{name: "Deleted", id: deleted, expected: []version{{vid: 3, tombstone: true}, {vid: 2}, {vid: 1}}},
		{name: "Recreated", id: recreated, expected: []version{{vid: 3}, {vid: 2, tombstone: true}, {vid: 1}}},
		{name: "Destroyed", id: destroyed, expected: []version{{vid: 3, tombstone: true, destroyed: true}}},
		{name: "CreatedAfterDestroy", id: created, expected: []version{{vid: 5}, {vid: 4, tombstone: true, destroyed: true}}},
		{name: "Missing", id: ulid.MakeSecure(), expected: nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			listed := readCollection(t, db, ducks.ID, func(c *store.Collection) (listed []version) {
				iter := c.Versions(tc.id)
				defer iter.Release()

				for iter.Next() {
					key := iter.Key()
					require.Equal(t, tc.id, key.ObjectID(), "expected only versions of the requested object")

					meta, err := iter.Object().Metadata()
					require.NoError(t, err, "could not decode the metadata of a version")
					require.Equal(t, key.Version(), meta.Version.Scalar, "expected the version to be stored under its key")
					listed = append(listed, version{vid: key.Version().VID, tombstone: meta.IsTombstone(), destroyed: meta.IsDestroyed()})
				}
				require.NoError(t, iter.Error(), "expected no error iterating over the versions")
				return listed
			})
			require.Equal(t, tc.expected, listed, "expected every version of the object from newest to oldest")
		})
	}
}

func TestCollectionCount(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	// A nested bucket (like an index) is not an object, so it is never counted.
	err := db.DB().Update(func(tx *bbolt.Tx) error {
		_, err := tx.Bucket(ducks.ID[:]).CreateBucket([]byte("index"))
		return err
	})
	require.NoError(t, err, "could not create a nested bucket in the collection")

	count := func(t *testing.T) uint64 {
		t.Helper()
		return readCollection(t, db, ducks.ID, func(c *store.Collection) uint64 {
			n, err := c.Count()
			require.NoError(t, err, "could not count the objects in the collection")
			return n
		})
	}

	// The objects written by the steps, so that later steps can refer to them.
	var a, b, c ulid.ULID
	create := func(id *ulid.ULID) func(*store.Collection) error {
		return func(col *store.Collection) error {
			meta := &metadata.Metadata{ObjectID: *id}
			if err := col.Create(meta, []byte(`{"color":"green"}`)); err != nil {
				return err
			}
			*id = meta.ObjectID
			return nil
		}
	}

	// Each step writes to the collection and the count is checked after it, so that
	// the count is shown to follow creates, updates, deletes, and destroys.
	steps := []struct {
		name     string
		write    func(*store.Collection) error
		expected uint64
	}{
		{name: "Empty", write: nil, expected: 0},
		{name: "CreateA", write: create(&a), expected: 1},
		{name: "CreateB", write: create(&b), expected: 2},
		{name: "CreateC", write: create(&c), expected: 3},
		{name: "UpdateA", write: func(col *store.Collection) error {
			return col.Update(&metadata.Metadata{ObjectID: a}, []byte(`{"color":"teal"}`), nil)
		}, expected: 3},
		{name: "DeleteB", write: func(col *store.Collection) error { return col.Delete(b) }, expected: 2},
		{name: "DestroyC", write: func(col *store.Collection) error { return col.Destroy(c) }, expected: 1},
		{name: "DestroyDeletedB", write: func(col *store.Collection) error { return col.Destroy(b) }, expected: 1},
		{name: "RecreateB", write: create(&b), expected: 2},
		{name: "RecreateC", write: create(&c), expected: 3},
		{name: "DeleteA", write: func(col *store.Collection) error { return col.Delete(a) }, expected: 2},
	}

	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			if step.write != nil {
				require.NoError(t, writeObject(t, db, ducks.ID, step.write), "could not write to the collection")
			}
			require.Equal(t, step.expected, count(t), "expected the count of live objects after the write")
		})
	}
}

// Marks a delete in the history passed to writeHistory.
const deleteVersion = "\x00delete"

// Writes the history of an object with the write methods and returns its object ID.
// Each entry is one version: deleteVersion deletes the object, and any other entry is
// the color of a document that creates the object (if it does not exist) or updates
// it. An empty color stores an empty document. The MIME type of each version is
// application/x-vN where N is its version ID, so versions can be told apart.
func writeHistory(t *testing.T, db *store.Store, collectionID ulid.ULID, history ...string) ulid.ULID {
	t.Helper()
	var (
		id   ulid.ULID
		live bool
	)

	for i, entry := range history {
		meta := &metadata.Metadata{ObjectID: id, MIME: fmt.Sprintf("application/x-v%d", i+1)}

		var data []byte
		if entry != "" {
			data = []byte(fmt.Sprintf(`{"color":%q}`, entry))
		}

		err := writeObject(t, db, collectionID, func(c *store.Collection) error {
			switch {
			case entry == deleteVersion:
				live = false
				return c.Delete(id)
			case live:
				return c.Update(meta, data, nil)
			default:
				live = true
				return c.Create(meta, data)
			}
		})
		require.NoError(t, err, "could not write version %d of the object history", i+1)
		id = meta.ObjectID
	}
	return id
}

// A stored version of an object, as read directly from the collection bucket.
type storedObject struct {
	meta      *metadata.Metadata
	data      []byte
	tombstone bool
}

// Writes versions of the object directly to the collection bucket, so that tests do
// not depend on the write methods. Each tombstone argument is one version, in order;
// tombstone versions have no data and other versions store the data. The object
// creation time of every version is the creation time of the first version.
func putObjectVersions(t *testing.T, db *store.Store, collectionID, id ulid.ULID, data []byte, tombstones ...bool) {
	t.Helper()
	err := db.DB().Update(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(collectionID[:])
		var (
			parent  *lamport.Scalar
			created time.Time
		)
		for _, tombstone := range tombstones {
			scalar := testPID.Next(parent)
			now := time.Now()
			if created.IsZero() {
				created = now
			}

			meta := &metadata.Metadata{
				ObjectID:     id,
				CollectionID: collectionID,
				Version: &metadata.Version{
					Scalar:    scalar,
					Region:    testRegion,
					Parent:    parent,
					Tombstone: tombstone,
					Created:   now,
				},
				Created:  created,
				Modified: now,
			}

			var vdata []byte
			if !tombstone {
				vdata = data
			}

			obj, err := object.Marshal(meta, vdata)
			require.NoError(t, err, "could not marshal an object version")
			require.NoError(t, bucket.Put(keys.New(id, &scalar), obj), "could not store an object version")
			parent = &scalar
		}
		return nil
	})
	require.NoError(t, err, "could not write the object versions")
}

// Returns every stored version of the object in version order.
func storedObjectVersions(t *testing.T, db *store.Store, collectionID, id ulid.ULID) (versions []storedObject) {
	t.Helper()
	err := db.DB().View(func(tx *bbolt.Tx) error {
		cursor := tx.Bucket(collectionID[:]).Cursor()
		for key, value := cursor.Seek(id[:]); key != nil && bytes.HasPrefix(key, id[:]); key, value = cursor.Next() {
			if value == nil {
				continue
			}

			obj := object.Object(value)
			meta, err := obj.Metadata()
			require.NoError(t, err, "could not decode the metadata of a stored object version")
			require.Equal(t, keys.Key(key).Version(), meta.Version.Scalar, "expected the version to be stored under the key of its version")

			data, err := obj.Data()
			require.NoError(t, err, "could not decode the data of a stored object version")
			versions = append(versions, storedObject{meta: meta, data: bytes.Clone(data), tombstone: obj.Tombstone()})
		}
		return nil
	})
	require.NoError(t, err, "could not read the object versions")
	return versions
}

// Runs the write in a write transaction on the collection, committing the transaction
// if the write succeeds and rolling it back otherwise. Returns the write error.
func writeObject(t *testing.T, db *store.Store, collectionID ulid.ULID, write func(*store.Collection) error) error {
	t.Helper()
	tx, err := db.Begin(nil)
	require.NoError(t, err, "could not begin a write transaction")
	defer tx.Rollback()

	c, err := tx.Collection(collectionID)
	require.NoError(t, err, "could not open the collection in a write transaction")

	if err = write(c); err != nil {
		return err
	}

	require.NoError(t, tx.Commit(), "could not commit the write transaction")
	return nil
}

// Runs the read in a read-only transaction on the collection and returns its result.
func readCollection[T any](t *testing.T, db *store.Store, collectionID ulid.ULID, read func(*store.Collection) T) T {
	t.Helper()
	tx, err := db.Begin(&store.TxOptions{ReadOnly: true})
	require.NoError(t, err, "could not begin a read-only transaction")
	defer tx.Rollback()

	c, err := tx.Collection(collectionID)
	require.NoError(t, err, "could not open the collection in a read-only transaction")
	return read(c)
}
