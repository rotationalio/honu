package store_test

import (
	"os"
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
)

func TestOpenDatabases(t *testing.T) {
	t.Run("CreatesSystemDatabase", func(t *testing.T) {
		// The data directory is created if it does not exist.
		dir := filepath.Join(t.TempDir(), "data")
		dbs := openDatabases(t, dir)

		_, err := os.Stat(filepath.Join(dir, "honu", "honu.db"))
		require.NoError(t, err, "expected the system database to be created in its own directory")
		require.NotNil(t, dbs.System(), "expected the registry to hold the system store")

		listed, err := dbs.List()
		require.NoError(t, err, "could not list the databases")
		require.Empty(t, listed, "expected a new registry to have no databases")
	})

	t.Run("InvalidIdentity", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		conf := databasesConfig(dir)
		conf.PID = 0

		dbs, err := store.OpenDatabases(&conf)
		require.ErrorContains(t, err, "pid", "expected the registry to reject an invalid identity")
		require.Nil(t, dbs, "expected no registry when the identity is invalid")

		_, err = os.Stat(dir)
		require.ErrorIs(t, err, os.ErrNotExist, "expected no data directory when the identity is invalid")
	})

	t.Run("MissingDatabaseFile", func(t *testing.T) {
		dir := t.TempDir()
		dbs := openDatabases(t, dir)
		require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "could not create the reef database")
		require.NoError(t, dbs.Close(), "could not close the registry")

		require.NoError(t, os.Remove(filepath.Join(dir, "reef", "reef.db")), "could not remove the reef database file")

		conf := databasesConfig(dir)
		_, err := store.OpenDatabases(&conf)
		require.ErrorIs(t, err, os.ErrNotExist, "expected a database in the catalog without a file to fail to open")
	})
}

// Regression: the system database is kept apart from the databases in its catalog. It
// is never in the catalog or among the open stores, even when a record for it reaches
// the catalog without going through Create, such as from a replica. Opening it as a
// database would block forever on the lock that the system store holds on its file.
func TestSystemDatabaseSeparate(t *testing.T) {
	dir := t.TempDir()
	dbs := openDatabases(t, dir)
	require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "could not create the reef database")
	require.ErrorIs(t, dbs.Create(&metadata.Database{Name: "HONU"}), errors.ErrReservedName, "expected the system database not to be created")

	// Requires that the registry holds only the reef store and lists only reef, and
	// that the system database is not reached by name.
	requireSeparate := func(t *testing.T, dbs *store.Databases) {
		t.Helper()
		require.Equal(t, []string{"reef"}, dbs.OpenNames(), "expected the system store not to be held with the database stores")

		listed, err := dbs.List()
		require.NoError(t, err, "could not list the databases")
		require.Len(t, listed, 1, "expected only the reef database to be listed")
		require.Equal(t, "reef", listed[0].Name, "expected only the reef database to be listed")

		_, err = dbs.Get(metadata.SystemDatabase)
		require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected no store for the system database by name")

		_, err = dbs.Retrieve(metadata.SystemDatabase)
		require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected no metadata for the system database")
	}

	// Create does not write a record for the system database to the catalog.
	honuID := store.DatabaseID(metadata.SystemDatabase)
	err := dbs.System().DB().View(func(tx *bbolt.Tx) error {
		catalog := tx.Bucket(store.SystemDatabases[:])
		require.NotNil(t, catalog, "expected the system store to have the catalog bucket")

		key, _ := catalog.Cursor().Seek(honuID[:])
		if key != nil {
			require.NotEqual(t, honuID, keys.Key(key).ObjectID(), "expected no catalog record for the system database")
		}
		return nil
	})
	require.NoError(t, err, "could not read the catalog")
	requireSeparate(t, dbs)

	// Plant a system database record in the catalog, as a replica could, then reopen.
	honu := &metadata.Database{
		ID:      honuID,
		Name:    metadata.SystemDatabase,
		Version: &metadata.Version{Scalar: lamport.Scalar{PID: 99, VID: 1}, Region: testRegion, Created: time.Now()},
	}
	data, err := object.MarshalSystem(honu)
	require.NoError(t, err, "could not marshal the system database record")

	err = dbs.System().DB().Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(store.SystemDatabases[:]).Put(keys.New(honu.ID, &honu.Version.Scalar), data)
	})
	require.NoError(t, err, "could not plant the system database record")
	requireSeparate(t, dbs)
	require.ErrorIs(t, dbs.Drop(metadata.SystemDatabase), errors.ErrDatabaseNotFound, "expected the system database not to be dropped")
	require.NoError(t, dbs.Close(), "could not close the registry")

	// Opening the system file twice blocks, so the reopen runs with a deadline.
	type result struct {
		dbs *store.Databases
		err error
	}

	opened := make(chan result, 1)
	go func() {
		conf := databasesConfig(dir)
		reopened, err := store.OpenDatabases(&conf)
		opened <- result{reopened, err}
	}()

	select {
	case reopened := <-opened:
		require.NoError(t, reopened.err, "could not reopen the registry")
		defer reopened.dbs.Close()
		requireSeparate(t, reopened.dbs)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "reopening the registry blocked on the system database file")
	}
}

func TestDatabasesCreate(t *testing.T) {
	dir := t.TempDir()
	dbs := openDatabases(t, dir)

	db := &metadata.Database{Name: "Cafe\u0301"}
	require.NoError(t, dbs.Create(db), "could not create the database")

	// The registry canonicalizes the name and sets the ID, version, and timestamps.
	require.Equal(t, "caf\u00e9", db.Name, "expected the name to be stored in canonical form")
	require.Equal(t, store.DatabaseID("caf\u00e9"), db.ID, "expected the ID to derive from the canonical name")
	require.NotNil(t, db.Version, "expected the database to have a version")
	require.Equal(t, uint32(testPID), db.Version.Scalar.PID, "expected the version to be written by the replica")
	require.Nil(t, db.Version.Parent, "expected the first version to have no parent")
	require.False(t, db.Created.IsZero(), "expected the creation time to be set")
	require.Equal(t, db.Created, db.Modified, "expected a new database to be modified when it is created")

	_, err := os.Stat(filepath.Join(dir, "caf\u00e9", "caf\u00e9.db"))
	require.NoError(t, err, "expected the database file to be named by the canonical name")

	// The database is found by any form of its name.
	for _, name := range []string{"caf\u00e9", "CAFE\u0301", "CAF\u00c9"} {
		_, err = dbs.Get(name)
		require.NoError(t, err, "expected to get the store of %q", name)

		retrieved, err := dbs.Retrieve(name)
		require.NoError(t, err, "expected to retrieve the metadata of %q", name)
		require.Equal(t, db.ID, retrieved.ID, "expected %q to retrieve the created database", name)
	}

	listed, err := dbs.List()
	require.NoError(t, err, "could not list the databases")
	require.Len(t, listed, 1, "expected the created database to be listed")
	require.Equal(t, db.ID, listed[0].ID, "expected the created database to be listed")

	errs := []struct {
		name string
		db   *metadata.Database
		err  error
	}{
		{"Exists", &metadata.Database{Name: "caf\u00e9"}, errors.ErrDatabaseExists},
		{"ExistsOtherCase", &metadata.Database{Name: "CAF\u00c9"}, errors.ErrDatabaseExists},
		{"Reserved", &metadata.Database{Name: "honu"}, errors.ErrReservedName},
		{"ReservedOtherCase", &metadata.Database{Name: "HoNu"}, errors.ErrReservedName},
		{"WithID", &metadata.Database{ID: ulid.Make(), Name: "lagoon"}, errors.ErrCreateID},
	}

	for _, tc := range errs {
		t.Run(tc.name, func(t *testing.T) {
			require.ErrorIs(t, dbs.Create(tc.db), tc.err, "expected the database to be rejected")
		})
	}

	t.Run("Nil", func(t *testing.T) {
		var verrs errors.ValidationErrors
		require.ErrorAs(t, dbs.Create(nil), &verrs, "expected a nil database to be rejected as a validation error")
	})

	// The system database is never reached by name.
	_, err = dbs.Get("honu")
	require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected the system store not to be returned by name")

	_, err = dbs.Retrieve("HONU")
	require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected the system database not to be retrieved")
}

func TestDatabasesDrop(t *testing.T) {
	dir := t.TempDir()
	dbs := openDatabases(t, dir)

	created := &metadata.Database{Name: "reef"}
	require.NoError(t, dbs.Create(created), "could not create the database")

	reef, err := dbs.Get("reef")
	require.NoError(t, err, "could not get the store of the database")
	require.NoError(t, reef.New(&metadata.Collection{Name: "turtles"}), "could not create a collection")

	require.NoError(t, dbs.Drop("REEF"), "expected the database to be dropped by any case of its name")

	_, err = os.Stat(filepath.Join(dir, "reef"))
	require.ErrorIs(t, err, os.ErrNotExist, "expected the directory of the dropped database to be removed")

	_, err = dbs.Get("reef")
	require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected no store for a dropped database")

	_, err = dbs.Retrieve("reef")
	require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected no metadata for a dropped database")

	require.ErrorIs(t, dbs.Drop("reef"), errors.ErrDatabaseNotFound, "expected a dropped database not to be dropped again")
	require.ErrorIs(t, dbs.Drop("lagoon"), errors.ErrDatabaseNotFound, "expected a missing database not to be dropped")
	require.ErrorIs(t, dbs.Drop("Honu"), errors.ErrDatabaseNotFound, "expected the system database not to be dropped")

	listed, err := dbs.List()
	require.NoError(t, err, "could not list the databases")
	require.Empty(t, listed, "expected a dropped database not to be listed")

	// The handle held from before the drop is closed.
	_, err = reef.Collections()
	require.ErrorIs(t, err, errors.ErrClosed, "expected the store of a dropped database to be closed")

	t.Run("Recreate", func(t *testing.T) {
		db := &metadata.Database{Name: "Reef"}
		require.NoError(t, dbs.Create(db), "expected a dropped database to be created again")
		require.Equal(t, created.ID, db.ID, "expected the recreated database to have the same ID")
		require.NotNil(t, db.Version.Parent, "expected the recreated database to follow its tombstone")
		require.True(t, created.Version.Scalar.Before(db.Version.Parent), "expected the tombstone to follow the dropped version")
		require.True(t, db.Version.Parent.Before(&db.Version.Scalar), "expected the new version to follow the tombstone")

		reef, err := dbs.Get("reef")
		require.NoError(t, err, "could not get the store of the recreated database")

		collections, err := reef.Collections()
		require.NoError(t, err, "could not list the collections of the recreated database")
		require.Empty(t, collections, "expected the recreated database to start with no collections")
	})
}

// Dropping a database waits for the transactions that are open on its store, and the
// store returns ErrClosed to transactions begun afterwards.
func TestDatabasesDropWaitsForTransactions(t *testing.T) {
	dbs := openDatabases(t, t.TempDir())
	require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "could not create the database")

	reef, err := dbs.Get("reef")
	require.NoError(t, err, "could not get the store of the database")

	tx, err := reef.Begin(&store.TxOptions{ReadOnly: true})
	require.NoError(t, err, "could not begin a read transaction")

	dropped := make(chan error, 1)
	go func() { dropped <- dbs.Drop("reef") }()

	select {
	case err := <-dropped:
		require.Fail(t, "drop returned with a transaction open", "error: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	require.NoError(t, tx.Rollback(), "could not roll back the read transaction")

	select {
	case err := <-dropped:
		require.NoError(t, err, "expected the drop to finish when the transaction ends")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "drop did not return after the transaction ended")
	}

	_, err = reef.Begin(&store.TxOptions{ReadOnly: true})
	require.ErrorIs(t, err, errors.ErrClosed, "expected a transaction begun after the drop to fail")
}

func TestDatabasesReopen(t *testing.T) {
	dir := t.TempDir()
	dbs := openDatabases(t, dir)

	for _, name := range []string{"reef", "lagoon", "kelp"} {
		require.NoError(t, dbs.Create(&metadata.Database{Name: name}), "could not create database %s", name)
	}

	lagoon, err := dbs.Get("lagoon")
	require.NoError(t, err, "could not get the lagoon database")
	require.NoError(t, lagoon.New(&metadata.Collection{Name: "turtles"}), "could not create a collection")

	require.NoError(t, dbs.Drop("kelp"), "could not drop the kelp database")
	require.NoError(t, dbs.Close(), "could not close the registry")

	conf := databasesConfig(dir)
	dbs, err = store.OpenDatabases(&conf)
	require.NoError(t, err, "could not reopen the registry")
	defer dbs.Close()

	listed, err := dbs.List()
	require.NoError(t, err, "could not list the databases")

	names := make([]string, 0, len(listed))
	for _, db := range listed {
		names = append(names, db.Name)
	}
	require.ElementsMatch(t, []string{"reef", "lagoon"}, names, "expected the live databases to be listed after reopening")

	_, err = dbs.Get("kelp")
	require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected the dropped database not to be opened")

	lagoon, err = dbs.Get("lagoon")
	require.NoError(t, err, "expected the lagoon database to be opened")

	exists, err := lagoon.Has("turtles")
	require.NoError(t, err, "could not look up the collection")
	require.True(t, exists, "expected the collections of the database to be kept")
}

// Two databases can hold collections with the same name, which stay independent.
func TestDatabasesIndependent(t *testing.T) {
	dbs := openDatabases(t, t.TempDir())

	for _, name := range []string{"reef", "lagoon"} {
		require.NoError(t, dbs.Create(&metadata.Database{Name: name}), "could not create database %s", name)

		db, err := dbs.Get(name)
		require.NoError(t, err, "could not get database %s", name)
		require.NoError(t, db.New(&metadata.Collection{Name: "turtles"}), "expected database %s to create its own turtles collection", name)
	}

	require.NoError(t, dbs.Drop("reef"), "could not drop the reef database")

	lagoon, err := dbs.Get("lagoon")
	require.NoError(t, err, "could not get the lagoon database")

	exists, err := lagoon.Has("turtles")
	require.NoError(t, err, "could not look up the collection")
	require.True(t, exists, "expected dropping reef not to affect the collections of lagoon")
}

func TestDatabasesReadOnly(t *testing.T) {
	dir := t.TempDir()
	dbs := openDatabases(t, dir)
	require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "could not create the database")
	require.NoError(t, dbs.Close(), "could not close the registry")

	conf := databasesConfig(dir)
	conf.Store.ReadOnly = true

	dbs, err := store.OpenDatabases(&conf)
	require.NoError(t, err, "could not open the registry in read-only mode")
	defer dbs.Close()

	_, err = dbs.Get("reef")
	require.NoError(t, err, "expected a read-only registry to open its databases")

	require.ErrorIs(t, dbs.Create(&metadata.Database{Name: "lagoon"}), errors.ErrReadOnlyDB, "expected a read-only registry not to create databases")
	require.ErrorIs(t, dbs.Drop("reef"), errors.ErrReadOnlyDB, "expected a read-only registry not to drop databases")
}

// Opens a registry in the directory that is closed when the test ends.
func openDatabases(t *testing.T, dir string) *store.Databases {
	t.Helper()
	conf := databasesConfig(dir)

	dbs, err := store.OpenDatabases(&conf)
	require.NoError(t, err, "could not open the registry")
	t.Cleanup(func() { dbs.Close() })
	return dbs
}

// Returns a valid configuration that stores its databases in the directory.
func databasesConfig(dir string) config.Config {
	return config.Config{
		PID:    uint32(testPID),
		Region: testRegion,
		Store:  config.StoreConfig{DataDir: dir},
	}
}
