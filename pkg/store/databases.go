package store

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
)

// Databases is the registry of the databases on a replica. It opens the store of the
// system database and the store of every database that the system database's catalog
// lists, and creates and drops databases. Each database is stored in the data
// directory in its own directory, named by the canonical name of the database, which
// holds a bbolt file of the same name:
//
//	$HONU_DATA_DIR/honu/honu.db
//	$HONU_DATA_DIR/reef/reef.db
//
// The catalog is the databases collection of the system database (SystemDatabases): a
// versioned metadata.Database record for each database, keyed by its ID (see
// DatabaseID). Dropping a database writes a tombstone record, so that the drop can
// replicate.
//
// Databases is safe to use from multiple goroutines.
type Databases struct {
	sync.RWMutex

	// Held for writing by creates and drops, and for reading by backups, which need the
	// set of databases not to change while they copy them. It is taken before the lock
	// of the registry.
	catalog sync.RWMutex

	// Ensures that only one backup job runs at a time to prevent backups from causing
	// a denial of service on the database server.
	backups backupRunner

	conf   config.Config
	dir    string
	system *Store
	stores map[string]*Store // the stores of the live databases, by canonical name
}

// OpenDatabases opens the system database and every database in its catalog from the
// data directory of the configuration, creating the data directory and the system
// database if they do not exist. The configuration is validated first, so that no
// store is opened without a valid replica identity.
func OpenDatabases(conf *config.Config) (dbs *Databases, err error) {
	if err = conf.Validate(); err != nil {
		return nil, err
	}

	dbs = &Databases{
		conf:   *conf,
		dir:    conf.Store.DataDir,
		stores: make(map[string]*Store),
	}

	// A replica must not start with only some of the databases of a restore.
	if unfinished, err := exists(filepath.Join(dbs.dir, restoreMarker)); err != nil {
		return nil, err
	} else if unfinished {
		return nil, ErrUnfinishedRestore
	}

	if err = os.MkdirAll(dbs.databaseDir(metadata.SystemDatabase), 0700); err != nil {
		return nil, fmt.Errorf("could not create the system database directory: %w", err)
	}

	if dbs.system, err = OpenSystem(&dbs.conf, dbs.databasePath(metadata.SystemDatabase)); err != nil {
		return nil, fmt.Errorf("could not open the system database: %w", err)
	}

	// The system database is locked, so no other process is writing a backup here.
	if err = removeStaleBackups(dbs.dir); err != nil {
		dbs.Close()
		return nil, fmt.Errorf("could not remove the files of an unfinished backup: %w", err)
	}

	// The admin user is created on a fresh replica, so that it can be managed. The
	// configuration sets the admin username and password together, or neither.
	if dbs.conf.Auth.AdminUsername != "" {
		if err = dbs.system.bootstrapAdmin(dbs.conf.Auth.AdminUsername, dbs.conf.Auth.AdminPassword); err != nil {
			dbs.Close()
			return nil, fmt.Errorf("could not bootstrap the admin user: %w", err)
		}
	}

	// The replica signs tokens with its own key, which is created when it has none that
	// is valid, or when its current key is near expiry. The seeds of the keys are kept in
	// the secret directory of the system database, which is not replicated.
	if err = dbs.system.EnsureSigningKey(dbs.secretDirectory(), time.Now(), dbs.conf.Auth.GetKeyLifetime(), dbs.conf.Auth.GetKeyLeadTime()); err != nil {
		dbs.Close()
		return nil, fmt.Errorf("could not ensure the signing key: %w", err)
	}

	// Open the store of every live database in the catalog. A database is only added
	// to the catalog after its store is created, so its file must exist.
	var catalog []*metadata.Database
	if catalog, err = dbs.List(); err != nil {
		dbs.Close()
		return nil, err
	}

	for _, db := range catalog {
		path := dbs.databasePath(db.Name)
		if _, err = os.Stat(path); err != nil {
			dbs.Close()
			return nil, fmt.Errorf("could not open database %s: %w", db.Name, err)
		}

		var store *Store
		if store, err = Open(&dbs.conf, path); err != nil {
			dbs.Close()
			return nil, fmt.Errorf("could not open database %s: %w", db.Name, err)
		}
		dbs.stores[db.Name] = store
	}

	return dbs, nil
}

// System returns the store of the system database, which holds the collections that
// belong to the whole replica.
func (dbs *Databases) System() *Store {
	return dbs.system
}

// SigningKey returns the key that this replica signs tokens with at now: the key of this
// replica that is valid at now and has the latest not before time, breaking ties by the
// greater key ID. The key is found through the signing key index, and its seed is read
// from the secret directory. Keys of other replicas are not used, since their seeds are
// not held here. ErrNoSigningKeys is returned if no key of this replica is valid, which
// does not happen while the replica is running because OpenDatabases ensures one.
func (dbs *Databases) SigningKey(now time.Time) (key *sign.Key, err error) {
	// A key without a seed, such as one from before the replica was restored from a
	// backup, cannot sign.
	usable := func(key *sign.Key) (bool, error) {
		return hasSeed(key, dbs.secretDirectory())
	}

	if key, err = dbs.system.signingKeyAt(dbs.conf.PID, now, usable); err != nil {
		return nil, err
	}

	if err = key.ReadSeed(dbs.secretDirectory()); err != nil {
		return nil, fmt.Errorf("could not read the seed of signing key %s: %w", key.ID, err)
	}
	return key, nil
}

// The directory that holds the seeds of the signing keys of this replica. The seeds are
// kept beside the system database, which is not replicated, rather than in the store.
func (dbs *Databases) secretDirectory() string {
	return filepath.Join(dbs.databaseDir(metadata.SystemDatabase), "secret")
}

// Get returns the store of the database with the name, which is matched by its
// canonical form. ErrDatabaseNotFound is returned if the database does not exist or
// has been dropped, and for the system database, which is not reached by name.
func (dbs *Databases) Get(name string) (*Store, error) {
	dbs.RLock()
	defer dbs.RUnlock()

	store, ok := dbs.stores[metadata.CanonicalName(name)]
	if !ok {
		return nil, errors.ErrDatabaseNotFound
	}
	return store, nil
}

// List returns the metadata of every database in the catalog that has not been
// dropped, in ID order. The system database is not listed.
func (dbs *Databases) List() (databases []*metadata.Database, err error) {
	var tx *bbolt.Tx
	if tx, err = dbs.system.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	catalog := tx.Bucket(SystemDatabases[:])

	// Keys are sorted by database ID then by version, so the versions of each database
	// are contiguous and the latest version is the last one.
	var latest []byte
	emit := func() error {
		if latest == nil {
			return nil
		}

		db := &metadata.Database{}
		if err := object.UnmarshalSystem(object.Object(latest), db); err != nil {
			return fmt.Errorf("could not decode database metadata: %w", err)
		}

		// The system database is never in the catalog, but a record for it (from a bad
		// write or a replica) must not be listed: OpenDatabases would open the locked
		// system file a second time and block forever.
		if !db.IsTombstone() && db.Name != metadata.SystemDatabase {
			databases = append(databases, db)
		}
		return nil
	}

	var prefix []byte
	cursor := catalog.Cursor()
	for key, data := cursor.First(); key != nil; key, data = cursor.Next() {
		if data == nil || keys.Key(key).Check() != nil {
			continue
		}

		if prefix != nil && !bytes.HasPrefix(key, prefix) {
			if err = emit(); err != nil {
				return nil, err
			}
		}
		prefix, latest = keys.Key(key).ObjectPrefix(), data
	}

	if err = emit(); err != nil {
		return nil, err
	}
	return databases, nil
}

// Retrieve returns the metadata of the database with the name, which is matched by its
// canonical form. ErrDatabaseNotFound is returned if the database does not exist or
// has been dropped, and for the system database, which is not in the catalog.
func (dbs *Databases) Retrieve(name string) (db *metadata.Database, err error) {
	name = metadata.CanonicalName(name)
	if name == metadata.SystemDatabase {
		return nil, errors.ErrDatabaseNotFound
	}

	var tx *bbolt.Tx
	if tx, err = dbs.system.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	if db, err = latestDatabaseVersion(tx.Bucket(SystemDatabases[:]), name); err != nil {
		return nil, err
	}

	if db == nil || db.IsTombstone() {
		return nil, errors.ErrDatabaseNotFound
	}
	return db, nil
}

// Create creates a database and its store, and adds the database to the catalog. The
// metadata is validated (see metadata.Database.Validate) and its name is replaced with
// its canonical form; the store sets the ID (see DatabaseID), the version, and the
// creation and modification times. If a database with the same name was dropped, the
// new database is written as the next version after its tombstone and starts with no
// collections.
//
// ErrDatabaseExists is returned if the database already exists, ErrCreateID if the
// metadata has an ID, and ErrReadOnlyDB if the replica is read-only.
func (dbs *Databases) Create(db *metadata.Database) (err error) {
	if dbs.conf.Store.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	if db == nil {
		return errors.ValidationError(nil, errors.MissingField("database"))
	}

	if err = db.Validate(); err != nil {
		return err
	}

	if !db.ID.IsZero() {
		return errors.ErrCreateID
	}

	db.Canonicalize()
	db.ID = DatabaseID(db.Name)

	// Holding the lock for the whole creation serializes creates and drops, so that the
	// catalog and the open stores always agree.
	dbs.catalog.Lock()
	defer dbs.catalog.Unlock()

	dbs.Lock()
	defer dbs.Unlock()

	var tx *bbolt.Tx
	if tx, err = dbs.system.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	catalog := tx.Bucket(SystemDatabases[:])

	var prev *metadata.Database
	if prev, err = latestDatabaseVersion(catalog, db.Name); err != nil {
		return err
	}

	var parent *lamport.Scalar
	if prev != nil {
		if !prev.IsTombstone() {
			return errors.ErrDatabaseExists
		}
		parent = &prev.Version.Scalar
	}

	db.Version = &metadata.Version{
		Scalar:  dbs.system.pid.Next(parent),
		Region:  dbs.system.region,
		Parent:  parent,
		Created: time.Now(),
	}
	db.Created = db.Version.Created
	db.Modified = db.Version.Created

	if err = putDatabase(catalog, db); err != nil {
		return err
	}

	// Create the store before the catalog is committed, so that every database in the
	// catalog has a store. Files left by a dropped database whose directory could not
	// be removed are removed first, so that the new database starts empty.
	dir := dbs.databaseDir(db.Name)
	if err = os.RemoveAll(dir); err != nil {
		return fmt.Errorf("could not remove the files of a dropped database %s: %w", db.Name, err)
	}

	if err = os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("could not create the directory of database %s: %w", db.Name, err)
	}

	var store *Store
	if store, err = Open(&dbs.conf, dbs.databasePath(db.Name)); err != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("could not create the store of database %s: %w", db.Name, err)
	}

	if err = tx.Commit(); err != nil {
		store.Close()
		os.RemoveAll(dir)
		return fmt.Errorf("could not add database %s to the catalog: %w", db.Name, err)
	}

	dbs.stores[db.Name] = store
	return nil
}

// Drop drops the database with the name, which is matched by its canonical form, and
// all of its collections. A tombstone is written to the catalog, so that the drop
// replicates, then the store is closed, which waits for the transactions that are open
// on it to finish, and the database's directory is removed. Requests for the database
// that begin after the drop return ErrDatabaseNotFound or, if they hold its store,
// ErrClosed.
//
// ErrDatabaseNotFound is returned if the database does not exist or has been dropped,
// and for the system database, which cannot be dropped. ErrReadOnlyDB is returned if
// the replica is read-only.
func (dbs *Databases) Drop(name string) (err error) {
	if dbs.conf.Store.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	name = metadata.CanonicalName(name)

	dbs.catalog.Lock()
	defer dbs.catalog.Unlock()

	dbs.Lock()
	defer dbs.Unlock()

	store, ok := dbs.stores[name]
	if !ok {
		return errors.ErrDatabaseNotFound
	}

	var tx *bbolt.Tx
	if tx, err = dbs.system.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	catalog := tx.Bucket(SystemDatabases[:])

	var db *metadata.Database
	if db, err = latestDatabaseVersion(catalog, name); err != nil {
		return err
	}

	if db == nil || db.IsTombstone() {
		return fmt.Errorf("%w: %s", ErrNotInCatalog, name)
	}

	db.Tombstone(dbs.system.pid, dbs.system.region)
	if err = putDatabase(catalog, db); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("could not drop database %s from the catalog: %w", name, err)
	}

	// The drop is committed, so the database is removed from the registry even if its
	// files cannot be removed; Create removes any files that are left.
	delete(dbs.stores, name)

	if err = store.Close(); err != nil {
		logger.Error("could not close the store of a dropped database", slog.String("database", name), logger.Err(err))
	}

	if err = os.RemoveAll(dbs.databaseDir(name)); err != nil {
		logger.Error("could not remove the files of a dropped database", slog.String("database", name), logger.Err(err))
	}
	return nil
}

// Close closes the store of every database and of the system database, waiting for the
// transactions that are open on them to finish, and returns their errors.
func (dbs *Databases) Close() error {
	// A backup reads the stores, so it is stopped before they are closed.
	dbs.CancelBackups()

	dbs.Lock()
	defer dbs.Unlock()

	var errs []error
	for name, store := range dbs.stores {
		if err := store.Close(); err != nil {
			errs = append(errs, fmt.Errorf("could not close database %s: %w", name, err))
		}
	}
	clear(dbs.stores)

	if err := dbs.system.Close(); err != nil {
		errs = append(errs, fmt.Errorf("could not close the system database: %w", err))
	}
	return errors.Join(errs...)
}

// Returns the directory of the database with the canonical name.
func (dbs *Databases) databaseDir(name string) string {
	return filepath.Join(dbs.dir, name)
}

// Returns the path of the bbolt file of the database with the canonical name.
func (dbs *Databases) databasePath(name string) string {
	return filepath.Join(dbs.dir, name, name+".db")
}

// Returns the latest stored version of the database with the canonical name, which may
// be a tombstone, or nil if the catalog has no version of it.
func latestDatabaseVersion(catalog *bbolt.Bucket, name string) (db *metadata.Database, err error) {
	key, data := latestVersion(catalog, DatabaseID(name))
	if key == nil {
		return nil, nil
	}

	db = &metadata.Database{}
	if err = object.UnmarshalSystem(object.Object(data), db); err != nil {
		return nil, fmt.Errorf("could not decode the metadata of database %s: %w", name, err)
	}

	// Two names can derive the same ID if their hashes collide; the other database
	// blocks this name rather than being returned for it.
	if db.Name != name {
		return nil, fmt.Errorf("%w: database %s has the ID of database %s", ErrNameCollision, name, db.Name)
	}
	return db, nil
}

// Stores the metadata of the database as a version in the catalog.
func putDatabase(catalog *bbolt.Bucket, db *metadata.Database) (err error) {
	var data object.Object
	if data, err = object.MarshalSystem(db); err != nil {
		return fmt.Errorf("could not marshal the metadata of database %s: %w", db.Name, err)
	}

	if err = catalog.Put(keys.New(db.ID, &db.Version.Scalar), data); err != nil {
		return fmt.Errorf("could not store the metadata of database %s: %w", db.Name, err)
	}
	return nil
}
