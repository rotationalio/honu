package store_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

//===========================================================================
// Test Suite with underlying database
//===========================================================================

type honuTestSuite struct {
	suite.Suite
	conf  config.Config
	store *store.Store
}

func TestWriteableStore(t *testing.T) {
	tests := &honuTestSuite{
		conf: config.Config{
			PID:         1,
			Region:      region.DEVELOPMENT,
			Maintenance: false,
			Config: logger.Config{
				LogLevel:   logger.LevelDecoder(logger.LevelError),
				ConsoleLog: false,
			},
			BindAddr:     ":11111",
			ReadTimeout:  5 * time.Second,
			WriteTimeout: 5 * time.Second,
			IdleTimeout:  5 * time.Second,
			Store: config.StoreConfig{
				ReadOnly: false,
				DataDir:  t.TempDir(),
			},
		},
	}

	var err error
	tests.store, err = store.Open(&tests.conf, filepath.Join(tests.conf.Store.DataDir, "honu-test.db"))
	require.NoError(t, err, "failed to open store, could not start tests")

	suite.Run(t, tests)
}

func TestReadonlyStore(t *testing.T) {
	// Before implementing read-only stores, we need to create a database to read from.
	// If the database does not exist, then it cannot create it in read-only mode.
	t.Skip("skipping read-only tests until we have fixtures")

	tests := &honuTestSuite{
		conf: config.Config{
			PID:         1,
			Region:      region.DEVELOPMENT,
			Maintenance: false,
			Config: logger.Config{
				LogLevel:   logger.LevelDecoder(logger.LevelError),
				ConsoleLog: false,
			},
			BindAddr:     ":11111",
			ReadTimeout:  5 * time.Second,
			WriteTimeout: 5 * time.Second,
			IdleTimeout:  5 * time.Second,
			Store: config.StoreConfig{
				ReadOnly: true,
				DataDir:  t.TempDir(),
			},
		},
	}
	fmt.Println(filepath.Join(tests.conf.Store.DataDir, "honu-test.db"))

	var err error
	tests.store, err = store.Open(&tests.conf, filepath.Join(tests.conf.Store.DataDir, "honu-test.db"))
	require.NoError(t, err, "failed to open store, could not start tests")

	suite.Run(t, tests)
}

//===========================================================================
// Writeable and Read-Only Store Tests
//===========================================================================

func (s *honuTestSuite) TestInitialized() {
	// In read-only mode, the collections should not be overwritten.
	require := s.Require()

	db := s.store.DB()
	require.NotNil(db, "store db should not be nil")

	collections := []ulid.ULID{
		store.SystemCollections,
		store.SystemAccessControl,
	}

	tx, err := db.Begin(false)
	require.NoError(err, "could not begin read-only transaction")
	defer tx.Rollback()

	// Ensure all of the collection buckets exist.
	for _, collection := range collections {
		bucket := tx.Bucket(collection[:])
		require.NotNil(bucket, "collection bucket %s should exist", collection)
	}

	// The collections of the whole replica are only held by the system store.
	for _, collection := range []ulid.ULID{store.SystemReplicas, store.SystemUsers, store.SystemDatabases} {
		require.Nil(tx.Bucket(collection[:]), "collection bucket %s should only exist in the system store", collection)
	}
}

//===========================================================================
// Unit tests without underlying database
//===========================================================================

func TestSystemCollections(t *testing.T) {
	// System collections must be less than any ULID that would be generated.
	// They also must be sorted in a specific order for efficient access.
	collections := []ulid.ULID{
		store.SystemCollections,
		store.SystemReplicas,
		store.SystemAccessControl,
		store.SystemUsers,
		store.SystemDatabases,
	}

	require.True(t, sort.SliceIsSorted(collections, func(i, j int) bool {
		return bytes.Compare(collections[i][:], collections[j][:]) < 0
	}), "expected the system collection IDs to be sorted")

	for _, collection := range collections {
		require.True(t, bytes.HasPrefix(collection[:], store.SystemPrefix[:]), "expected system collection %s to have the system prefix", collection)
	}

	// All collection ULID timestamps must be less than 1984-04-07T09:21:07-06:00
	epoch, _ := time.Parse(time.RFC3339, "1984-04-07T09:21:07-06:00")
	for _, collection := range collections {
		ts := collection.Timestamp()
		require.True(t, ts.Before(epoch), "collection %s timestamp %s is not before epoch %s", collection, ts, epoch)
	}
}

// Regression: the IDs of the replicas and access control collections were swapped.
func TestSystemCollectionNames(t *testing.T) {
	require.Equal(t, "networking", string(store.SystemReplicas[6:]), "expected the replicas collection to have the networking ID")
	require.Equal(t, "accesslist", string(store.SystemAccessControl[6:]), "expected the access control collection to have the access list ID")
}

func Example_system_names() {
	convert := func(b []byte) string {
		s := make([]byte, 0, len(b))
		for i, c := range b {
			if c < 0x20 || c > 0x7E {
				if i == 0 {
					continue
				}
				s = append(s, ' ')
			} else {
				s = append(s, c)
			}
		}

		return string(s)
	}

	systemIDs := []ulid.ULID{
		store.SystemHonuAgent,
		store.SystemCollections,
		store.SystemReplicas,
		store.SystemAccessControl,
		store.SystemUsers,
		store.SystemDatabases,
	}

	for _, sysid := range systemIDs {
		ts := sysid.Timestamp()
		name := convert(sysid[:])

		fmt.Printf("%s (%s)\n", name, ts.UTC().Format(time.RFC3339))
	}

	// Output:
	// honu honuagent  (1984-03-19T12:08:28Z)
	// honu collection (1984-03-19T12:08:28Z)
	// honu networking (1984-03-19T12:08:28Z)
	// honu accesslist (1984-03-19T12:08:28Z)
	// honu identities (1984-03-19T12:08:28Z)
	// honu databases  (1984-03-19T12:08:28Z)
}

func TestOpenInvalidIdentity(t *testing.T) {
	// Regression: the store stamps its PID and region on every version it writes, so
	// it must not open with a PID of 0 (reserved for system versions) or no region.
	testCases := []struct {
		name   string
		pid    uint32
		region region.Region
		issue  string
	}{
		{"ZeroPID", 0, region.DEVELOPMENT, "pid must not be 0"},
		{"UnknownRegion", 8, region.UNKNOWN, "region must be a known region"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			conf := config.Config{
				PID:    tc.pid,
				Region: tc.region,
				Store: config.StoreConfig{
					DataDir: t.TempDir(),
				},
			}

			db, err := store.Open(&conf, filepath.Join(conf.Store.DataDir, "honu-test.db"))
			require.ErrorContains(t, err, tc.issue, "expected the store to reject an invalid identity")
			require.Nil(t, db, "expected no store to be returned when the identity is invalid")

			// The identity is validated before the database is opened.
			_, err = os.Stat(filepath.Join(conf.Store.DataDir, "honu-test.db"))
			require.ErrorIs(t, err, os.ErrNotExist, "expected no database file to be created when the identity is invalid")
		})
	}
}

func TestInitializedEmpty(t *testing.T) {
	// Test Setup
	conf := config.Config{
		PID:    uint32(8),
		Region: region.DEVELOPMENT,
		Store: config.StoreConfig{
			DataDir:  t.TempDir(),
			ReadOnly: false,
		},
	}

	version := lamport.Scalar{PID: 0, VID: 1}
	collections := []ulid.ULID{
		store.SystemCollections,
		store.SystemAccessControl,
	}

	// Ensure the store is initialized when the database is empty.
	bdb, err := bbolt.Open(filepath.Join(conf.Store.DataDir, "honu-test.db"), 0600, nil)
	require.NoError(t, err, "could not open bbolt for testing")

	// Helper method to check if a key exists in the database.
	hasKey := func(bdb *bbolt.DB, key []byte) (exists bool, err error) {
		err = bdb.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket(store.SystemCollections[:])
			if b == nil {
				return nil
			}

			if v := b.Get(key); v != nil {
				exists = true
			}
			return nil
		})
		return exists, err
	}

	// Ensure the collections do not exist.
	for _, collection := range collections {
		cKey := keys.New(collection, &version)
		exists, err := hasKey(bdb, cKey)
		require.NoError(t, err, "failed to check if collection exists")
		require.False(t, exists, "collection %s should exist", collection)
	}

	// Open the store to initialize the database.
	require.NoError(t, bdb.Close(), "could not close bbolt")

	db, err := store.Open(&conf, filepath.Join(conf.Store.DataDir, "honu-test.db"))
	require.NoError(t, err, "could not open store")

	// Ensure the collections now exist.
	for _, collection := range collections {
		cKey := keys.New(collection, &version)
		exists, err := hasKey(db.DB(), cKey)
		require.NoError(t, err, "failed to check if collection exists")
		require.True(t, exists, "collection %s should exist", collection)
	}
}

func TestOpenSystem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "honu.db")
	conf := config.Config{PID: uint32(testPID), Region: testRegion}

	// The collections of the system store, by ID and name.
	collections := map[ulid.ULID]string{
		store.SystemCollections:   "honu_collections",
		store.SystemAccessControl: "honu_access_control",
		store.SystemReplicas:      "replicas",
		store.SystemUsers:         "users",
		store.SystemDatabases:     "databases",
	}

	// Requires that the system store holds the metadata and the bucket of every one of
	// its collections, at the first system version.
	requireSystemCollections := func(t *testing.T, db *store.Store) {
		t.Helper()
		err := db.DB().View(func(tx *bbolt.Tx) error {
			meta := tx.Bucket(store.SystemCollections[:])
			require.NotNil(t, meta, "expected the system store to have the collections bucket")

			for id, name := range collections {
				require.NotNil(t, tx.Bucket(id[:]), "expected the system store to have a bucket for %s", name)

				data := meta.Get(keys.New(id, &lamport.Scalar{PID: 0, VID: 1}))
				require.NotNil(t, data, "expected the system store to have metadata for %s", name)

				info := &metadata.Collection{}
				require.NoError(t, object.UnmarshalSystem(object.Object(data), info), "could not decode the metadata of %s", name)
				require.Equal(t, name, info.Name, "expected the system collection %s to have its name", id)
				require.Equal(t, store.SystemHonuAgent, info.Owner, "expected the honu agent to own %s", name)
			}
			return nil
		})
		require.NoError(t, err, "could not read the system store")
	}

	db, err := store.OpenSystem(&conf, path)
	require.NoError(t, err, "could not open the system store")
	requireSystemCollections(t, db)

	// System collections are not listed with the collections of the database.
	listed, err := db.Collections()
	require.NoError(t, err, "could not list the collections of the system store")
	require.Empty(t, listed, "expected the system collections not to be listed")
	require.NoError(t, db.Close(), "could not close the system store")

	// Opening the system store again keeps its collections and passes its checks.
	db, err = store.OpenSystem(&conf, path)
	require.NoError(t, err, "could not open the system store again")
	requireSystemCollections(t, db)
	require.NoError(t, db.Close(), "could not close the reopened system store")
}

// Regression: a database file that was first opened as a user store does not have the
// collections of the whole replica, so it fails the checks of the system store rather
// than being used without them when it is opened read-only.
func TestOpenSystemReadOnlyUserStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reef.db")
	conf := config.Config{PID: uint32(testPID), Region: testRegion}

	db, err := store.Open(&conf, path)
	require.NoError(t, err, "could not open the user store")
	require.NoError(t, db.Close(), "could not close the user store")

	conf.Store.ReadOnly = true
	db, err = store.OpenSystem(&conf, path)
	require.ErrorContains(t, err, "missing metadata for collection replicas", "expected a user store to fail the system store checks")
	require.Nil(t, db, "expected no store when the checks fail")
}

//===========================================================================
// Fixtures Management
//===========================================================================

// Returned by the functions passed to View and Update to check that their error is
// returned and that an Update is rolled back.
var errTxFunc = errors.New("transaction function failed")

func TestStoreViewUpdate(t *testing.T) {
	db := openCollectionsStore(t)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, db.New(ducks), "could not create the ducks collection")

	// Creates an object in the ducks collection in the transaction.
	create := func(tx *store.Tx, meta *metadata.Metadata) error {
		c, err := tx.Collection(ducks.ID)
		if err != nil {
			return err
		}
		return c.Create(meta, []byte(`{"color":"green"}`))
	}

	// Returns true if the object exists, read in a View.
	exists := func(t *testing.T, id ulid.ULID) (exists bool) {
		t.Helper()
		err := db.View(func(tx *store.Tx) (err error) {
			exists, err = tx.Exists(ducks.ID, id)
			return err
		})
		require.NoError(t, err, "could not check if the object exists")
		return exists
	}

	// Every transaction must be closed once View or Update returns.
	requireNoOpenTx := func(t *testing.T) {
		t.Helper()
		require.Zero(t, db.DB().Stats().OpenTxN, "expected no read transaction to be left open")
	}

	t.Run("UpdateCommits", func(t *testing.T) {
		meta := &metadata.Metadata{}
		require.NoError(t, db.Update(func(tx *store.Tx) error { return create(tx, meta) }), "expected the update to commit")
		require.True(t, exists(t, meta.ObjectID), "expected the committed object to exist")
		requireNoOpenTx(t)
	})

	t.Run("UpdateRollsBack", func(t *testing.T) {
		tests := []struct {
			name   string
			panics bool
			fn     func(tx *store.Tx, meta *metadata.Metadata) error
		}{
			{name: "Error", fn: func(tx *store.Tx, meta *metadata.Metadata) error {
				if err := create(tx, meta); err != nil {
					return err
				}
				return errTxFunc
			}},
			{name: "Panic", panics: true, fn: func(tx *store.Tx, meta *metadata.Metadata) error {
				if err := create(tx, meta); err != nil {
					return err
				}
				panic(errTxFunc)
			}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				meta := &metadata.Metadata{ObjectID: ulid.MakeSecure()}
				update := func() error { return db.Update(func(tx *store.Tx) error { return tc.fn(tx, meta) }) }

				if tc.panics {
					require.PanicsWithValue(t, errTxFunc, func() { update() }, "expected the panic to propagate from Update")
				} else {
					require.ErrorIs(t, update(), errTxFunc, "expected the error of the function to be returned")
				}

				require.False(t, exists(t, meta.ObjectID), "expected the write to be rolled back")
				requireNoOpenTx(t)

				// The write lock is released, so another update can run.
				require.NoError(t, db.Update(func(tx *store.Tx) error { return create(tx, &metadata.Metadata{}) }), "expected a later update to run")
			})
		}
	})

	t.Run("ViewIsReadOnly", func(t *testing.T) {
		err := db.View(func(tx *store.Tx) error { return create(tx, &metadata.Metadata{}) })
		require.ErrorIs(t, err, errors.ErrReadOnlyTx, "expected a write in a view to be rejected")
		requireNoOpenTx(t)
	})

	t.Run("ViewReturnsError", func(t *testing.T) {
		require.ErrorIs(t, db.View(func(*store.Tx) error { return errTxFunc }), errTxFunc, "expected the error of the function to be returned")
		requireNoOpenTx(t)
	})

	t.Run("ClosedAfterReturn", func(t *testing.T) {
		for name, run := range map[string]func(func(*store.Tx) error) error{"View": db.View, "Update": db.Update} {
			var saved *store.Tx
			require.NoError(t, run(func(tx *store.Tx) error { saved = tx; return nil }), "expected %s to succeed", name)

			_, err := saved.Collection(ducks.ID)
			require.ErrorIs(t, err, errors.ErrTxClosed, "expected the transaction to be closed after %s returns", name)
		}
		requireNoOpenTx(t)
	})
}

// Update is rejected by a read-only store, and both View and Update are rejected by a
// closed store, without running the function.
func TestStoreViewUpdateRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "honu-test.db")
	conf := config.Config{PID: uint32(testPID), Region: testRegion, Store: config.StoreConfig{DataDir: filepath.Dir(path)}}

	db, err := store.Open(&conf, path)
	require.NoError(t, err, "could not open the writable store")
	require.NoError(t, db.Close(), "could not close the writable store")

	called := func(*store.Tx) error {
		require.Fail(t, "the transaction function must not run")
		return nil
	}

	t.Run("ReadOnlyStore", func(t *testing.T) {
		roconf := conf
		roconf.Store.ReadOnly = true

		rodb, err := store.Open(&roconf, path)
		require.NoError(t, err, "could not open the store in read-only mode")
		defer rodb.Close()

		require.ErrorIs(t, rodb.Update(called), errors.ErrReadOnlyDB, "expected a read-only store to reject an update")
		require.NoError(t, rodb.View(func(*store.Tx) error { return nil }), "expected a read-only store to allow a view")
	})

	t.Run("ClosedStore", func(t *testing.T) {
		require.ErrorIs(t, db.View(called), errors.ErrClosed, "expected a closed store to reject a view")
		require.ErrorIs(t, db.Update(called), errors.ErrClosed, "expected a closed store to reject an update")

		_, err := db.Collections()
		require.ErrorIs(t, err, errors.ErrClosed, "expected a closed store to reject reading its collections")
		require.NoError(t, db.Close(), "expected a closed store to be closed again without error")
	})
}
