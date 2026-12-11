package store

import (
	"bytes"
	"fmt"
	"log/slog"
	"time"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/iterator"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// Collections are subsets of the Store that allow access to related objects. Each
// object in a collection is prefixed by the collection ID, ensuring that the objects
// are grouped together and can be accessed efficiently.
type Collection struct {
	metadata.Collection
	bkt      *bbolt.Bucket `json:"-" msg:"-"`
	pid      lamport.PID   `json:"-" msg:"-"` // the process ID stamped on every version written
	region   region.Region `json:"-" msg:"-"` // the region stamped on every version written
	readOnly bool          `json:"-" msg:"-"` // true if the collection was opened in a read-only transaction
}

//===========================================================================
// Object Management
//===========================================================================

// List all of the objects in the collection, returning an iterator that will allow the
// caller to either simply iterate over the keys or to actually retrieve the objects in
// a memory-efficient manner.
func (c *Collection) List() iterator.Iterator {
	// Iterator.New expects an uninitialized cursor, so we don't call First() here.
	return iterator.New(c.bkt.Cursor())
}

// List all of the objects in the collection that match the specified query. An iterator
// is returned that will allow the caller to either simply iterate over the keys
// or to actually retrieve the objects in a memory-efficient manner.
func (c *Collection) Query() iterator.Iterator {
	return iterator.Empty(errors.ErrNotImplemented)
}

// Has returns true if the object with the specified ID has any version (including
// tombstones) stored in the collection. See Exists() for checking if the latest version
// of the object is not a tombstone.
func (c *Collection) Has(id ulid.ULID) bool {
	key, _ := latestVersion(c.bkt, id)
	return key != nil
}

// Exists returns true if the object with the specified ID exists in the collection
// and the latest version is not a tombstone.
func (c *Collection) Exists(id ulid.ULID) bool {
	key, data := latestVersion(c.bkt, id)
	return key != nil && !object.Object(data).Tombstone()
}

// Empty the collection by adding a tombstone version to all of the objects in the
// collection. These objects cannot be accessed directly any longer but their version
// history is preserved. This is different from the Collection.Truncate method which
// removes all objects and their versions from the collection.
func (c *Collection) Empty() error {
	return errors.ErrNotImplemented
}

// Create a new object in the collection. The store assigns a ULID as the object ID
// unless the caller sets a 16 byte ObjectID, which lets callers keep their own IDs
// (e.g. UUIDs). ErrAlreadyExists is returned if the latest version of the object is
// live. Note that because of the replicated nature of Honu, we can't guarantee that
// the object was uniquely created, however it will guarantee that the object version
// history starts from the current object and branches can be detected later.
//
// A new object is written as version 1. If the object was deleted, it is recreated by
// writing the next version after its tombstone, with the tombstone as its parent, so
// that the creation replicates as a newer version than the deletion (a version 1 would
// lose to the tombstone under last-writer-wins). The version history is kept and the
// creation time is the time of the recreation.
//
// The store sets the collection ID, version, creation, and modification time; values
// set in the metadata are overridden without error.
//
// NOTE: the metadata pointer will be modified to include the assigned version and
// ID, and timestamps, so the caller can use the modified instance after the call.
func (c *Collection) Create(meta *metadata.Metadata, data []byte) (err error) {
	if err = c.checkWritable(); err != nil {
		return err
	}

	if meta.ObjectID.IsZero() {
		meta.ObjectID = ulid.MakeSecure()
	}

	var prev *metadata.Metadata
	if prev, err = c.latestStored(meta.ObjectID); err != nil {
		return err
	}

	var parent *lamport.Scalar
	if prev != nil {
		if !prev.IsTombstone() {
			return errors.ErrAlreadyExists
		}

		tombstone := prev.Version.Scalar
		parent = &tombstone
	}

	// Set the fields that are managed by the store.
	meta.CollectionID = c.ID
	meta.Version = &metadata.Version{
		Scalar:    c.pid.Next(parent),
		Region:    c.region,
		Parent:    parent,
		Tombstone: false,
		Created:   time.Now(),
	}
	meta.Created = meta.Version.Created
	meta.Modified = meta.Version.Created

	return c.put(meta, data)
}

// Retrieve the latest version of the object with the given key from the collection. If
// the object is a tombstone record or if the key is not in the store, then a not found
// error will be returned. If a version is specified that version will be retrieved,
// even if it is a tombstone record; version does not exist is returned instead of
// not found in this case.
func (c *Collection) Retrieve(key keys.Key) (object.Object, error) {
	return nil, nil
}

// Returns an iterator of all versions of the object; iterating from the most recent
// version to the oldest. Tombstone versions are included by the iterator.
func (c *Collection) Versions() iterator.Iterator {
	return iterator.Empty(errors.ErrNotImplemented)
}

// Update an object by writing a new version whose parent is the latest version of the
// object; every earlier version is kept. ErrNotFound is returned if the object has no
// stored version or if its latest version is a tombstone (it was deleted). Because of
// the replicated nature of Honu, we can't guarantee that the object doesn't exist
// somewhere else in the cluster but this will prevent updates locally until that
// created version is replicated.
//
// If expected is not nil, ErrVersionConflict is returned unless the latest version of
// the object is the expected version, so that a caller can make sure it is updating
// the version that it read. A nil expected version skips the check.
//
// The object is identified by meta.ObjectID. The store sets the collection ID, version,
// creation, and modification time; the creation time is kept from the latest version
// and other values set in the metadata are overridden without error.
//
// NOTE: the metadata pointer will be modified to include the assigned version and
// timestamps, so the caller can use the modified instance after the call.
func (c *Collection) Update(meta *metadata.Metadata, data []byte, expected *lamport.Scalar) (err error) {
	if err = c.checkWritable(); err != nil {
		return err
	}

	var prev *metadata.Metadata
	if prev, err = c.latest(meta.ObjectID); err != nil {
		return err
	}

	if expected != nil && !expected.Equals(&prev.Version.Scalar) {
		return errors.ErrVersionConflict
	}

	// Set the fields that are managed by the store.
	parent := prev.Version.Scalar
	meta.CollectionID = c.ID
	meta.Version = &metadata.Version{
		Scalar:    c.pid.Next(&parent),
		Region:    c.region,
		Parent:    &parent,
		Tombstone: false,
		Created:   time.Now(),
	}
	meta.Created = prev.Created
	meta.Modified = meta.Version.Created

	return c.put(meta, data)
}

// Delete an object from the collection by writing a tombstone version with no data
// whose parent is the latest version of the object. The object will not be returned
// in list queries or retrieval but the version history of the object is preserved,
// and the object can be created again (see Create). ErrNotFound is returned if the
// object has no stored version or if it has already been deleted.
//
// The tombstone keeps the object ID, collection ID, owner, group, and creation time of
// the latest version; all other metadata is removed (see metadata.Metadata.Tombstone).
func (c *Collection) Delete(id ulid.ULID) (err error) {
	if err = c.checkWritable(); err != nil {
		return err
	}

	var meta *metadata.Metadata
	if meta, err = c.latest(id); err != nil {
		return err
	}

	meta.Tombstone(c.pid, c.region)
	return c.put(meta, nil)
}

// Restore an earlier version of an object by writing a new version that copies the
// data and metadata of the specified version. The new version's parent is the latest
// version of the object (not the restored version), so the version history remains a
// single chain. Restoring a version of a deleted object brings the object back with
// the data of that version.
//
// If the specified version is already the latest version, nothing is written and the
// latest version is returned without error. ErrNotFound is returned if the object has
// no stored version, ErrVersionNotFound if the version is not in the history of the
// object, and ErrRestoreTombstone if the version is a tombstone (use Delete instead).
//
// The store sets the collection ID, version, and modification time. The creation time
// is kept from the latest version, or is the time of the restore if the object was
// deleted (the same as recreating it with Create).
//
// The metadata of the latest version of the object is returned, so that the caller
// can see the version that was written.
func (c *Collection) Restore(id ulid.ULID, version lamport.Scalar) (meta *metadata.Metadata, err error) {
	if err = c.checkWritable(); err != nil {
		return nil, err
	}

	var latest *metadata.Metadata
	if latest, err = c.latestStored(id); err != nil {
		return nil, err
	}

	if latest == nil {
		return nil, errors.ErrNotFound
	}

	if latest.Version.Scalar.Equals(&version) {
		if latest.IsTombstone() {
			return nil, errors.ErrRestoreTombstone
		}
		return latest, nil
	}

	value := c.bkt.Get(keys.New(id, &version))
	if value == nil {
		return nil, errors.ErrVersionNotFound
	}

	obj := object.Object(value)
	if meta, err = obj.Metadata(); err != nil {
		return nil, fmt.Errorf("could not decode version %s of object %s: %w", version.String(), id, err)
	}

	if meta.IsTombstone() {
		return nil, errors.ErrRestoreTombstone
	}

	// Copy the data so that it does not point into the bbolt memory map, which can be
	// remapped when the transaction writes to the database.
	var data []byte
	if data, err = obj.Data(); err != nil {
		return nil, fmt.Errorf("could not decode version %s of object %s: %w", version.String(), id, err)
	}
	data = bytes.Clone(data)

	// Set the fields that are managed by the store.
	parent := latest.Version.Scalar
	meta.CollectionID = c.ID
	meta.Version = &metadata.Version{
		Scalar:    c.pid.Next(&parent),
		Region:    c.region,
		Parent:    &parent,
		Tombstone: false,
		Created:   time.Now(),
	}
	meta.Modified = meta.Version.Created

	if latest.IsTombstone() {
		meta.Created = meta.Version.Created
	} else {
		meta.Created = latest.Created
	}

	if err = c.put(meta, data); err != nil {
		return nil, err
	}
	return meta, nil
}

// Destroy the object and all of its versions from the collection. This method adds a
// truncated record to the object, which is replicated to all replicas. Any object that
// gets created with the same key in the future will start from version 1, even if
// the truncation happens concurrently with the creation of the new object.
func (c *Collection) Destroy(key keys.Key) error {
	return errors.ErrNotImplemented
}

//===========================================================================
// Collection Helper Methods
//===========================================================================

// Returns the metadata of the latest version of the object. ErrNotFound is returned if
// the object has no stored version or if its latest version is a tombstone.
func (c *Collection) latest(id ulid.ULID) (meta *metadata.Metadata, err error) {
	if meta, err = c.latestStored(id); err != nil {
		return nil, err
	}

	if meta == nil || meta.IsTombstone() {
		return nil, errors.ErrNotFound
	}
	return meta, nil
}

// Returns the metadata of the latest stored version of the object, which may be a
// tombstone, or nil if the object has no stored version.
func (c *Collection) latestStored(id ulid.ULID) (meta *metadata.Metadata, err error) {
	key, data := latestVersion(c.bkt, id)
	if key == nil {
		return nil, nil
	}

	if meta, err = object.Object(data).Metadata(); err != nil {
		return nil, fmt.Errorf("could not decode object %s: %w", id, err)
	}
	return meta, nil
}

// Marshals the object and stores it under the key of its object ID and version. The
// key is built from the metadata rather than with meta.Key(), which caches the key and
// would return a stale key if the caller reused the metadata.
func (c *Collection) put(meta *metadata.Metadata, data []byte) (err error) {
	var obj object.Object
	if obj, err = object.Marshal(meta, data); err != nil {
		return fmt.Errorf("could not marshal object %s: %w", meta.ObjectID, err)
	}

	if err = c.bkt.Put(keys.New(meta.ObjectID, &meta.Version.Scalar), obj); err != nil {
		return fmt.Errorf("could not store object %s: %w", meta.ObjectID, err)
	}
	return nil
}

// Returns ErrReadOnlyTx if the collection was opened in a read-only transaction, so
// that writes are rejected before they reach bbolt.
func (c *Collection) checkWritable() error {
	if c.readOnly {
		return errors.ErrReadOnlyTx
	}
	return nil
}

// Returns the ID of the collection with the specified identifier (an ID or a name),
// without checking that the collection exists or has been dropped. A name is resolved
// by deriving its ID (see CollectionID), and is also returned so that the caller can
// check that the stored collection has that name (see matchesName).
func resolveCollectionID(identifier any) (collectionID ulid.ULID, name string, err error) {
	if collectionID, name, err = collectionIdentifier(identifier); err != nil {
		return ulid.Zero, "", err
	}

	if collectionID.IsZero() {
		collectionID = CollectionID(name)
	}
	return collectionID, name, nil
}

// Returns true if the collection was looked up by ID (name is empty) or if its name is
// the name it was looked up by. Two names can derive the same ID if their hashes
// collide, and a lookup by one name must not return the collection with the other.
func matchesName(meta *metadata.Collection, name string) bool {
	return name == "" || meta.Name == name
}

// Returns the latest stored version of the collection with the specified ID, which
// may be a tombstone, or nil if no version is stored. ErrRepairCollection is returned
// if the version cannot be decoded.
func latestCollectionVersion(collections *bbolt.Bucket, collectionID ulid.ULID) (meta *metadata.Collection, err error) {
	key, data := latestVersion(collections, collectionID)
	if key == nil {
		return nil, nil
	}

	meta = &metadata.Collection{}
	if err = object.UnmarshalSystem(object.Object(data), meta); err != nil {
		logger.Error("failed to unmarshal collection metadata", slog.String("collectionID", collectionID.String()), logger.Err(err))
		return nil, errors.ErrRepairCollection
	}
	return meta, nil
}

// Returns the latest version of the collection with the specified ID. ErrNoCollection
// is returned if no version is stored or if the latest version is a tombstone (the
// collection was dropped), and ErrRepairCollection if the version cannot be decoded.
func latestCollection(collections *bbolt.Bucket, collectionID ulid.ULID) (meta *metadata.Collection, err error) {
	if meta, err = latestCollectionVersion(collections, collectionID); err != nil {
		return nil, err
	}

	if meta == nil || meta.IsTombstone() {
		return nil, errors.ErrNoCollection
	}
	return meta, nil
}

// Returns the latest version of the collection with the specified identifier (an ID
// or a name). ErrNoCollection is returned if the collection does not exist or has been
// dropped.
func lookupCollection(collections *bbolt.Bucket, identifier any) (meta *metadata.Collection, err error) {
	var (
		collectionID ulid.ULID
		name         string
	)

	if collectionID, name, err = resolveCollectionID(identifier); err != nil {
		return nil, err
	}

	if meta, err = latestCollection(collections, collectionID); err != nil {
		return nil, err
	}

	if !matchesName(meta, name) {
		return nil, errors.ErrNoCollection
	}
	return meta, nil
}

// Returns either an ULID or a name from the specified identifier, returning an error
// if the identifier is not valid (e.g. zero valued or not a collection name).
// NOTE: this method will not return a system collection ID or name.
func collectionIdentifier(identifier any) (id ulid.ULID, name string, err error) {
	switch v := identifier.(type) {
	case string:
		name = v
	case ulid.ULID:
		id = v
	default:
		return ulid.Zero, "", errors.ErrCollectionIdentifier
	}

	if id.IsZero() {
		if name == "" {
			return ulid.Zero, "", errors.ErrCollectionIdentifier
		}

		if err = metadata.ValidateName(name); err != nil {
			return ulid.Zero, "", err
		}
	} else {
		if bytes.HasPrefix(id[:], SystemPrefix[:]) {
			return ulid.Zero, "", errors.ErrCollectionIdentifier
		}
	}

	return id, name, nil
}
