package store

import (
	"bytes"
	"fmt"
	"sync/atomic"
	"time"

	"go.etcd.io/bbolt"
	berrors "go.etcd.io/bbolt/errors"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// System collections, indexes, and users are used for internal database management and
// are directly identified by a unique ID that is less than any ULID that would be
// generated since they are before March 20, 1984 (and all ULIDs should be generated
// after September, 2025). These IDs are hardcoded to ensure that they are always
// available and do not change between database instances.
//
// Every store holds SystemCollections and SystemAccessControl. Only the system store
// (see OpenSystem) holds the collections that belong to the whole replica:
// SystemReplicas, SystemUsers, and SystemDatabases.
var (
	SystemPrefix        = [5]byte{0x00, 0x68, 0x6f, 0x6e, 0x75}
	SystemHonuAgent     = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x00, 0x68, 0x6f, 0x6e, 0x75, 0x61, 0x67, 0x65, 0x6e, 0x74, 0x00})
	SystemCollections   = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x00, 0x63, 0x6f, 0x6c, 0x6c, 0x65, 0x63, 0x74, 0x69, 0x6f, 0x6e})
	SystemReplicas      = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x01, 0x6e, 0x65, 0x74, 0x77, 0x6f, 0x72, 0x6b, 0x69, 0x6e, 0x67})
	SystemAccessControl = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x02, 0x61, 0x63, 0x63, 0x65, 0x73, 0x73, 0x6c, 0x69, 0x73, 0x74})
	SystemUsers         = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x03, 0x69, 0x64, 0x65, 0x6e, 0x74, 0x69, 0x74, 0x69, 0x65, 0x73})
	SystemUsernameIndex = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x07, 0x75, 0x73, 0x65, 0x72, 0x6e, 0x61, 0x6d, 0x65, 0x00, 0x00})
	SystemDatabases     = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x04, 0x64, 0x61, 0x74, 0x61, 0x62, 0x61, 0x73, 0x65, 0x73, 0x00})
	SystemSigning       = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x05, 0x73, 0x69, 0x67, 0x6e, 0x69, 0x6e, 0x67, 0x00, 0x00, 0x00})
	SystemSigningIndex  = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x06, 0x73, 0x69, 0x67, 0x6e, 0x69, 0x6e, 0x64, 0x65, 0x78, 0x00})
)

// Store implements local database functionality for interaction with objects and their
// metadata on disk. All external accessors of the store (with the possible exception
// of database backups) should use the Store to ensure proper isolation, consistency,
// durability, and atomicity of operations.
//
// The Store is thread-safe and can be used safely from multiple goroutines. Go
// routines should provide a cancelable context to ensure database operations do not
// proceed after cancellation.
//
// The Store maintains the versioning of object accesses, so all writes must be
// serialized through the store. Additionally the Store maintains all of the indexes
// associated with the database, and maintains all constraints such as uniqueness.
type Store struct {
	conf   config.StoreConfig
	db     *bbolt.DB
	closed atomic.Bool   // set by Close, so that new transactions return ErrClosed
	system bool          // true if the store holds the replica-wide system collections
	pid    lamport.PID   // the process ID stamped on every version the store writes
	region region.Region // the region stamped on every version the store writes
}

// Open the store of a database from the bbolt file at path, which is created if it
// does not exist; its directory must already exist. The file is locked while the
// store is open, so no other Store or process can open it. The Store can be used by
// multiple goroutines, and sequences their access to disk.
//
// The PID and region in the configuration identify the replica; the store stamps them
// on every version that it writes. The configuration is validated before the file is
// opened, so that a store cannot be opened without a valid identity. If the store is
// read-only (see config.StoreConfig), the file must already be initialized.
func Open(conf *config.Config, path string) (s *Store, err error) {
	return open(conf, path, false)
}

// OpenSystem opens the store of the honu system database, like Open. The system store
// also holds the collections that belong to the whole replica: SystemReplicas,
// SystemUsers, and SystemDatabases.
func OpenSystem(conf *config.Config, path string) (s *Store, err error) {
	return open(conf, path, true)
}

func open(conf *config.Config, path string, system bool) (s *Store, err error) {
	if err = conf.Validate(); err != nil {
		return nil, err
	}

	s = &Store{
		conf:   conf.Store,
		system: system,
		pid:    lamport.PID(conf.PID),
		region: conf.Region,
	}

	// TODO: better open with options.
	opts := *bbolt.DefaultOptions
	opts.InitialMmapSize = conf.Store.InitialMmapSize
	if s.db, err = bbolt.Open(path, 0600, &opts); err != nil {
		return nil, err
	}

	// Ensure the database is initialized and ready for use.
	if err = s.initialize(); err != nil {
		s.db.Close()
		return nil, err
	}

	// Check that the database in in a ready state.
	if err = s.check(); err != nil {
		s.db.Close()
		return nil, err
	}

	return s, nil
}

// Close the store and release all resources associated with it. Close waits for the
// transactions that are open on the store to finish; transactions begun after Close is
// called return ErrClosed. Close can be called more than once and concurrently with
// other methods of the store.
func (s *Store) Close() error {
	s.closed.Store(true)
	return s.db.Close()
}

// Begins a bbolt transaction, or returns ErrClosed if the store is closed, including
// when it is closed after the closed check and before the transaction begins.
func (s *Store) begin(writable bool) (*bbolt.Tx, error) {
	if s.closed.Load() {
		return nil, errors.ErrClosed
	}

	tx, err := s.db.Begin(writable)
	if err != nil {
		if errors.Is(err, berrors.ErrDatabaseNotOpen) {
			return nil, errors.ErrClosed
		}
		return nil, err
	}
	return tx, nil
}

//===========================================================================
// Transactions Handling
//===========================================================================

// Begin starts a new transaction. Multiple read-only transactions can be used
// concurrently but only one write transaction can be used at a time. Starting multiple
// write transactions will cause the calls to block and be serialized until the current
// write transaction finishes.
//
// Transactions must be either committed or rolled back when they are no longer needed
// to release the associated resources. If a transaction is not committed or rolled
// back, pages in the database will not be freed and other transactions may be remain
// deadlocked.
func (s *Store) Begin(opts *TxOptions) (tx *Tx, err error) {
	if opts == nil {
		opts = &TxOptions{}
	}

	// ReadOnly checks
	if s.conf.ReadOnly && !opts.ReadOnly {
		return nil, errors.ErrReadOnlyDB
	}

	tx = &Tx{
		opts:   opts,
		pid:    s.pid,
		region: s.region,
	}

	if tx.tx, err = s.begin(!opts.ReadOnly); err != nil {
		return nil, err
	}

	return tx, nil
}

// View runs fn in a read-only transaction, which is rolled back when fn returns, even
// if fn panics. The error returned by fn is returned. The transaction, and anything
// read from it (such as an iterator), must not be used after fn returns.
func (s *Store) View(fn func(*Tx) error) (err error) {
	var tx *Tx
	if tx, err = s.Begin(&TxOptions{ReadOnly: true}); err != nil {
		return err
	}
	defer tx.Rollback()

	return fn(tx)
}

// Update runs fn in a write transaction, which is committed if fn returns nil and
// rolled back if fn returns an error or panics. The error returned by fn, or the error
// of the commit, is returned. Only one write transaction runs at a time, so fn should
// return quickly; the transaction must not be used after fn returns.
func (s *Store) Update(fn func(*Tx) error) (err error) {
	var tx *Tx
	if tx, err = s.Begin(nil); err != nil {
		return err
	}
	defer tx.Rollback()

	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

//===========================================================================
// Collection Management
//===========================================================================

// Returns a list of the collections that the store is maintaining excluding any system
// collections that are used for internal database management. Only the metadata is
// returned for each collection, so any collection operations must be performed after
// opening the collection by its ID or name.
// TODO: check permissions and ACLs to ensure the user is allowed to read collections.
func (s *Store) Collections() (collections []*metadata.Collection, err error) {
	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var bucket *bbolt.Bucket
	if bucket = tx.Bucket(SystemCollections[:]); bucket == nil {
		return nil, errors.ErrNotInitialized
	}

	// Keys are sorted by collection ID then by version, so the versions of each
	// collection are contiguous and the latest version is the last one. Only the
	// latest version of each collection is decoded.
	var latest []byte
	emit := func() error {
		if latest == nil {
			return nil
		}

		// Collection metadata is stored as a system object (see New).
		c := &metadata.Collection{}
		if err := object.UnmarshalSystem(object.Object(latest), c); err != nil {
			return err
		}

		// Dropped collections are not returned.
		if c.IsTombstone() {
			return nil
		}

		collections = append(collections, c)
		return nil
	}

	var prefix []byte
	cursor := bucket.Cursor()
	for key, data := cursor.First(); key != nil; key, data = cursor.Next() {
		// Skip nested buckets, which have nil values, and any key that is not a
		// collection version key.
		if data == nil || keys.Key(key).Check() != nil {
			continue
		}

		// Skip system collections; the object ID is the first part of the key.
		if bytes.HasPrefix(key, SystemPrefix[:]) {
			continue
		}

		// The previous collection's versions are complete when the prefix changes.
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

	return collections, nil
}

// Creates a new collection with the given name. The collection ID is derived from the
// name (see CollectionID), so replicas that create the same collection independently
// agree on its ID. The name is case-insensitive and must be unique within the store. It
// must not contain spaces or punctuation other than underscores and dashes, and cannot
// start with a number or a dash. The name and the names of the indexes are replaced
// with their canonical forms (see metadata.CanonicalName), which are stored.
//
// If a collection with the same name was dropped, the new collection is written as the
// next version after the tombstone, so that the creation replicates as a newer version
// than the drop. ErrCollectionExists is returned if the collection already exists.
//
// This method will set the collection version, ID, creation, and modification time;
// any data already set in the collection info will be overridden without error.
//
// Any indexes defined on the collection are validated (see metadata.Collection.Validate)
// and created with the collection; their IDs are derived from the collection ID and
// their names.
// Documents stored in a collection with indexes must be JSON or msgpack.
// TODO: check permissions and ACLs to ensure the user is allowed to create the collection.
func (s *Store) New(info *metadata.Collection) (err error) {
	// Readonly checks
	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	// Validate the info to ensure a collection can be created.
	if err = info.Validate(); err != nil {
		return err
	}

	// A collection must not have an ID set.
	if !info.ID.IsZero() {
		return errors.ErrCreateID
	}

	// Names are stored in their canonical form. The ID is derived from the name, so the
	// index IDs can be derived before the transaction begins.
	info.Canonicalize()
	setIndexIDs(CollectionID(info.Name), info.Indexes)

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	// Get the collections bucket to create the new collection info in.
	// No nil checks are required because if not initialized correctly a nil panic will occur.
	collections := tx.Bucket(SystemCollections[:])

	// The ID is derived from the name, so a stored version with this ID is either this
	// collection or one that was dropped. A live collection with a different name has
	// a colliding hash and blocks the creation too.
	info.ID = CollectionID(info.Name)

	var prev *metadata.Collection
	if prev, err = latestCollectionVersion(collections, info.ID); err != nil {
		return err
	}

	var parent *lamport.Scalar
	if prev != nil {
		if !prev.IsTombstone() {
			return errors.ErrCollectionExists
		}
		parent = &prev.Version.Scalar
	}

	// Update the collection info to set the version and creation time.
	info.Version = &metadata.Version{
		Scalar:    s.pid.Next(parent),
		Region:    s.region,
		Parent:    parent,
		Tombstone: false,
		Created:   time.Now(),
	}
	info.Created = info.Version.Created
	info.Modified = info.Version.Created

	// Encode the collection metadata to store in the database.
	var data object.Object
	if data, err = object.MarshalSystem(info); err != nil {
		return fmt.Errorf("could not marshal collection metadata %s: %w", info.Name, err)
	}

	// Store the collection metadata in the collections bucket.
	key := keys.New(info.ID, &info.Version.Scalar)
	if err = collections.Put(key, data); err != nil {
		return fmt.Errorf("could not store collection metadata %s: %w", info.Name, err)
	}

	// Create the bucket for the collection itself to hold its objects.
	var bucket *bbolt.Bucket
	if bucket, err = tx.CreateBucketIfNotExists(info.ID[:]); err != nil {
		return fmt.Errorf("could not create collection bucket %s: %w", info.Name, err)
	}

	if err = createIndexBuckets(bucket, info); err != nil {
		return err
	}

	return tx.Commit()
}

// Has returns true if the collection with the specified ID or name exists in the store.
// A dropped collection does not exist, even though its tombstone version is stored.
// TODO: check permissions and ACLs to ensure the user is allowed to read the collection.
func (s *Store) Has(identifier any) (exists bool, err error) {
	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return false, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	if _, err = lookupCollection(tx.Bucket(SystemCollections[:]), identifier); err != nil {
		if errors.Is(err, errors.ErrNoCollection) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Collection returns the latest metadata version of the specified collection using its
// identifier (e.g. either the collection ID or name). If the collection does not exist
// or has been dropped, an ErrNoCollection error is returned.
// TODO: check permissions and ACLs to ensure the user is allowed to read the collection.
func (s *Store) Collection(identifier any) (info *metadata.Collection, err error) {
	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	return lookupCollection(tx.Bucket(SystemCollections[:]), identifier)
}

// Modifies the metadata of an existing collection by writing a new version whose parent
// is the current version. The collection is identified by its ID if one is set and by
// its name otherwise. ErrNoCollection is returned if the collection does not exist or
// has been dropped.
//
// Collection names are immutable because the ID is derived from the name, so
// ErrNameImmutable is returned if the name is set and differs from the stored name.
// The store sets the ID, name, version, creation, and modification time; values set in
// the collection info are overridden without error. The stored indexes are kept and
// any indexes in the info are ignored, since creating or dropping an index requires
// building or deleting its bucket.
//
// NOTE: the info is modified to hold the new version, so the caller can use it after
// the call.
// TODO: check permissions and ACLs to ensure the user is allowed to modify the collection.
func (s *Store) Modify(info *metadata.Collection) (err error) {
	// Readonly checks
	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	var identifier any = info.Name
	if !info.ID.IsZero() {
		identifier = info.ID
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	collections := tx.Bucket(SystemCollections[:])

	var prev *metadata.Collection
	if prev, err = lookupCollection(collections, identifier); err != nil {
		return err
	}

	// A rename can only be detected when the collection is identified by its ID; a
	// lookup by name only finds a collection that has that name. A name that differs
	// only in case is the same name.
	if info.Name != "" && metadata.CanonicalName(info.Name) != prev.Name {
		return errors.ErrNameImmutable
	}

	// Set the fields that are managed by the store.
	info.ID = prev.ID
	info.Name = prev.Name
	info.Indexes = prev.Indexes
	info.Created = prev.Created
	if err = s.putCollection(collections, prev, info); err != nil {
		return err
	}

	return tx.Commit()
}

// Stores info as the next version of the collection after prev, setting its version
// and modification time. The other fields of info must already be set.
func (s *Store) putCollection(collections *bbolt.Bucket, prev, info *metadata.Collection) (err error) {
	info.Version = &metadata.Version{
		Scalar:    s.pid.Next(&prev.Version.Scalar),
		Region:    s.region,
		Parent:    &prev.Version.Scalar,
		Tombstone: false,
		Created:   time.Now(),
	}
	info.Modified = info.Version.Created

	var data object.Object
	if data, err = object.MarshalSystem(info); err != nil {
		return fmt.Errorf("could not marshal collection metadata %s: %w", info.Name, err)
	}

	key := keys.New(info.ID, &info.Version.Scalar)
	if err = collections.Put(key, data); err != nil {
		return fmt.Errorf("could not store collection metadata %s: %w", info.Name, err)
	}
	return nil
}

// Drop a collection, removing it from the store and deleting all of its contained
// objects. The collection can be recreated later with the same name, but all of the
// previous objects and their versions will be deleted.
//
// If a collection does not exist an ErrNoCollection error is returned.
//
// This operation is handled by deleting the collection bucket and any indexes from
// BoltDB then adding a tombstone record to the collection to replicate the deletion
// to all replicas and deletes all prior collection metadata versions to free up space.
//
// Use this operation to free up space in the database, but note that data deletion,
// history, and metadata will be lost. If you want to keep the version history of
// the objects in the collection, use the Collection.Empty method instead which adds
// a tombstone version to each object in the collection but keeps the version history
// intact.
//
// Edge case: there is a case where a collection is dropped concurrently with a
// collection modification and the modification wins the last writer wins policy. In
// this case, the collection should eventually be recreated on a subsequent replication.
// To avoid this, ensure that the drop operation happens in quorum or on the highest
// priority replica.
//
// TODO: check permissions and ACLs to ensure the user is allowed to drop the collection.
func (s *Store) Drop(identifier any) (err error) {
	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	collections := tx.Bucket(SystemCollections[:])

	// Fetch the latest version of the collection meta so that the tombstone is the
	// next version after it. A collection that has already been dropped is not found.
	var meta *metadata.Collection
	if meta, err = lookupCollection(collections, identifier); err != nil {
		return err
	}
	collectionID := meta.ID

	// Delete all collection versions to free up space.
	if err = deleteCollectionVersions(collections, collectionID); err != nil {
		return err
	}

	// Create the tombstone version for the collection to replicate the deletion.
	// Modify the current collection inline to prevent an allocation.
	meta.Tombstone(s.pid, s.region)

	var tdata object.Object
	if tdata, err = object.MarshalSystem(meta); err != nil {
		return fmt.Errorf("could not marshal tombstone collection meta: %w", err)
	}

	tkey := keys.New(meta.ID, &meta.Version.Scalar)
	if err = collections.Put(tkey, tdata); err != nil {
		return fmt.Errorf("could not store tombstone collection meta: %w", err)
	}

	// Delete the collection bucket to remove all of its objects and indexes.
	// NOTE: DeleteBucket removes the bucket and all nested buckets (including indexes)
	// and marks the pages as free.
	if err = tx.DeleteBucket(collectionID[:]); err != nil {
		return fmt.Errorf("could not delete collection bucket: %w", err)
	}

	return tx.Commit()
}

// Truncate a collection, removing all of its contained objects and versions, but
// keeping the collection and its indexes intact. This is fundamentally different to the
// Collection.Empty method which adds a new tombstone version to remove objects from
// the collection but keeps the version history intact.
//
// NOTE: truncate destroys every object in the collection (see Collection.Destroy),
// leaving a destroy marker for each object so that the truncation replicates to all
// replicas. An object created again after the truncation writes the next version after
// its destroy marker, so that the creation replicates as newer than the truncation (a
// version 1 would lose to the marker under last-writer-wins). Objects that this
// replica has not yet received from its peers when the truncation runs get no marker
// and are not truncated.
func (s *Store) Truncate(identifier any) error {
	return errors.ErrNotImplemented
}

// Empty the collection by adding a tombstone version to all of the objects in the
// collection. These objects cannot be accessed directly any longer but their version
// history is preserved. This is different from the Collection.Truncate method which
// removes all objects and their versions from the collection.
func (c *Collection) Empty() error {
	return errors.ErrNotImplemented
}

// Returns the underlying engine that the store is using for persistence. This is
// primarily used for testing and debugging purposes, and should be used with caution.
func (s *Store) DB() *bbolt.DB {
	return s.db
}

//===========================================================================
// Initialization
//===========================================================================

// Returns the system collections that the store holds: SystemCollections and
// SystemAccessControl in every store, and SystemReplicas, SystemUsers, and
// SystemDatabases in the system store as well. The users collection has a UNIQUE index
// on the username.
func (s *Store) defaultCollections() []*metadata.Collection {
	now := time.Now()
	collections := []*metadata.Collection{
		systemCollection(SystemCollections, "honu_collections", now),
		systemCollection(SystemAccessControl, "honu_access_control", now),
	}

	if s.system {
		collections = append(collections,
			systemCollection(SystemReplicas, "replicas", now),
			usersCollection(now),
			systemCollection(SystemDatabases, "databases", now),
			systemCollection(SystemSigning, "signing", now),
		)
	}
	return collections
}

// Returns the metadata of the users collection and its indexes.
func usersCollection(now time.Time) *metadata.Collection {
	users := systemCollection(SystemUsers, "users", now)
	users.Indexes = metadata.IndexList{{
		ID:    SystemUsernameIndex,
		Name:  "username",
		Type:  metadata.UNIQUE,
		Field: &metadata.Field{Name: "username", Type: metadata.StringField},
	}}
	return users
}

// Returns the metadata of a system collection, which is owned by the honu agent and
// written at the default first version for system collections.
func systemCollection(id ulid.ULID, name string, now time.Time) *metadata.Collection {
	return &metadata.Collection{
		ID:   id,
		Name: name,
		Version: &metadata.Version{
			Scalar:  lamport.Scalar{PID: 0, VID: 1},
			Created: now,
		},
		Owner:    SystemHonuAgent,
		Group:    SystemHonuAgent,
		Created:  now,
		Modified: now,
	}
}

func (s *Store) initialize() (err error) {
	if s.conf.ReadOnly {
		// If the store is read-only, do not attempt to initialize it.
		return nil
	}

	// Ensures that the system collections are created and initialized in the store and
	// that the system user is created with the correct permissions.
	defaultCollections := s.defaultCollections()

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	// Get the collections bucket to create the systems collection info in.
	var collectionsBucket *bbolt.Bucket
	if collectionsBucket, err = tx.CreateBucketIfNotExists(SystemCollections[:]); err != nil {
		return fmt.Errorf("could not create system collections bucket: %w", err)
	}

	for _, collection := range defaultCollections {
		// System collections are not updated except between versions of honu, so they
		// can be fetched directly with the hardcoded ID.
		collectionKey := keys.New(collection.ID, &collection.Version.Scalar)

		var exists bool
		if collectionMeta := collectionsBucket.Get(collectionKey); collectionMeta != nil {
			exists = true
		}

		if !exists {
			// Encode the collection metadata to store it in the database.
			var data object.Object
			if data, err = object.MarshalSystem(collection); err != nil {
				return fmt.Errorf("could not marshal collection metadata %s: %w", collection.Name, err)
			}

			if err = collectionsBucket.Put(collectionKey, data); err != nil {
				return fmt.Errorf("could not store collection metadata %s: %w", collection.Name, err)
			}
		}

		// Create the bucket for the collection itself to hold its objects.
		var cbckt *bbolt.Bucket
		if cbckt, err = tx.CreateBucketIfNotExists(collection.ID[:]); err != nil {
			return fmt.Errorf("could not create collection bucket %s: %w", collection.Name, err)
		}

		// If indexes are defined on the collection, ensure they are created.
		for _, idx := range collection.Indexes {
			if _, err = cbckt.CreateBucketIfNotExists(idx.ID[:]); err != nil {
				return fmt.Errorf("could not create index %s in %s: %w", idx.Name, collection.Name, err)
			}
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("could not commit initialize transaction: %w", err)
	}
	return nil
}

func (s *Store) check() (err error) {
	// Ensure that the system collections and indexes exist in the database.
	defaultCollections := s.defaultCollections()

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	// Get the collections bucket to check the systems collection info in.
	var collectionsBucket *bbolt.Bucket
	if collectionsBucket = tx.Bucket(SystemCollections[:]); collectionsBucket == nil {
		return fmt.Errorf("missing bucket %s for system collections", SystemCollections)
	}

	for _, collection := range defaultCollections {
		// System collections are not updated except between versions of honu, so they
		// can be fetched directly with the hardcoded ID.
		collectionKey := keys.New(collection.ID, &collection.Version.Scalar)

		if meta := collectionsBucket.Get(collectionKey); meta == nil {
			err = errors.Join(err, fmt.Errorf("missing metadata for collection %s (%s)", collection.Name, collection.ID))
			continue
		}

		// Ensure the bucket for the collection itself exists to hold its objects.
		var cbckt *bbolt.Bucket
		if cbckt = tx.Bucket(collection.ID[:]); cbckt == nil {
			err = errors.Join(err, fmt.Errorf("missing bucket for collection %s (%s)", collection.Name, collection.ID))
			continue
		}

		// If indexes are defined on the collection, ensure they are created.
		for _, idx := range collection.Indexes {
			if ibckt := cbckt.Bucket(idx.ID[:]); ibckt == nil {
				err = errors.Join(err, fmt.Errorf("missing index bucket %s in %s", idx.Name, collection.Name))
			}
		}
	}

	return err
}

// Returns the key and data of the latest version of the object with the specified ID
// in the bucket, or nil if no version of the object is stored. This works for objects
// in a collection bucket and for collection metadata in the collections bucket.
//
// Keys are sorted by object ID then by version (VID then PID, the same ordering as
// lamport.Compare), so the latest version is the last key with the object ID prefix.
// Rather than scanning every version, the cursor seeks to the first key after the
// object's versions and steps back. Nested buckets (such as indexes) have nil values
// and are skipped, as is any key that is not a versioned object key.
func latestVersion(bkt *bbolt.Bucket, oid ulid.ULID) (key, data []byte) {
	cursor := bkt.Cursor()

	var k, v []byte
	if limit := keys.New(oid, nil).ObjectLimit(); limit == nil {
		// The object ID is all 0xff bytes, so its versions are the last keys.
		k, v = cursor.Last()
	} else if k, _ = cursor.Seek(limit); k == nil {
		// No key sorts after the object's versions.
		k, v = cursor.Last()
	} else {
		k, v = cursor.Prev()
	}

	for ; k != nil && bytes.HasPrefix(k, oid[:]); k, v = cursor.Prev() {
		if v != nil && keys.Key(k).Check() == nil {
			return k, v
		}
	}
	return nil, nil
}
