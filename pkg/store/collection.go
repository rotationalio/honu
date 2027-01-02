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
	"go.rtnl.ai/honu/pkg/store/options"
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

	// Returns an empty record to decode a stored value into, if the collection holds
	// system records (see recordCollection); nil if it holds objects.
	newRecord func() systemRecord `json:"-" msg:"-"`
}

//===========================================================================
// Object Management
//===========================================================================

// List the latest version of each object in the collection in object ID order. By
// default only live objects are listed; deleted and destroyed objects are skipped
// unless the options include them. Nested buckets such as indexes are skipped. A nil
// opts lists every live object from the start of the collection.
//
// There is no limit or page token: the caller streams the objects from the iterator,
// which can move forward or backward. The values of skipped versions are not decoded,
// and the iterator must be released before the transaction ends.
func (c *Collection) List(opts *options.ListOptions) iterator.Iterator {
	// Iterator.Latest expects an unpositioned cursor, so First() is not called here.
	return iterator.Latest(c.bkt.Cursor(), opts)
}

// Count returns the number of live objects in the collection: objects whose latest
// version is not a tombstone or a destroy marker. The count is computed by scanning
// the latest version of each object (see List), which decodes only the version of
// each latest version and copies no values; v1 does not keep a counter, so that
// replicated writes do not have to update one.
func (c *Collection) Count() (n uint64, err error) {
	iter := c.List(nil)
	defer iter.Release()

	for iter.Next() {
		n++
	}

	if err = iter.Error(); err != nil {
		return 0, err
	}
	return n, nil
}

// Digest returns an iterator over the latest version of every object in the collection
// in object ID order, including tombstones and destroy markers, so that replicas can
// compare what they hold. The key of each entry gives the object ID (Key().ObjectID())
// and the latest version (Key().Version()); the values are not needed and should not be
// read. The iterator must be released before the transaction ends.
func (c *Collection) Digest() iterator.Iterator {
	return iterator.Latest(c.bkt.Cursor(), &options.ListOptions{
		IncludeTombstones: true,
		IncludeDestroyed:  true,
	})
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

// Create a new object in the collection. The store assigns a ULID as the object ID
// unless the caller sets a 16 byte ObjectID, which lets callers keep their own IDs
// (e.g. UUIDs). ErrAlreadyExists is returned if the latest version of the object is
// live. Note that because of the replicated nature of Honu, we can't guarantee that
// the object was uniquely created, however it will guarantee that the object version
// history starts from the current object and branches can be detected later.
//
// A new object is written as version 1. If the object was deleted or destroyed, it is
// recreated by writing the next version after its tombstone or destroy marker, with
// that version as its parent, so that the creation replicates as a newer version than
// the deletion (a version 1 would lose to the tombstone under last-writer-wins). The
// version history is kept and the creation time is the time of the recreation.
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

// Retrieve the latest version of the object with the specified ID, or the specified
// version if version is not nil. The stored object (its data and metadata) is copied
// out of the database, so it can be used after the transaction ends, but its metadata
// is not decoded; call Metadata on the returned object to decode it, or use the
// Metadata method of the collection if only the metadata is needed.
//
// ErrNotFound is returned if the object has never been stored, and ErrDeleted if its
// latest version is a tombstone (including a destroy marker). If a version is
// specified, that version is returned even if it is a tombstone, and
// ErrVersionNotFound is returned if it is not in the history of the object.
func (c *Collection) Retrieve(id ulid.ULID, version *lamport.Scalar) (_ object.Object, err error) {
	var obj object.Object
	if obj, err = c.lookup(id, version); err != nil {
		return nil, err
	}
	return bytes.Clone(obj), nil
}

// Metadata returns the metadata of the latest version of the object with the specified
// ID, or of the specified version if version is not nil, following the same rules and
// returning the same errors as Retrieve. The metadata is decoded directly from the
// database without copying the stored data, which is skipped; the decoded metadata
// does not reference database memory, so it can be used after the transaction ends.
func (c *Collection) Metadata(id ulid.ULID, version *lamport.Scalar) (meta *metadata.Metadata, err error) {
	var obj object.Object
	if obj, err = c.lookup(id, version); err != nil {
		return nil, err
	}

	if meta, err = obj.Metadata(); err != nil {
		return nil, fmt.Errorf("could not decode object %s: %w", id, err)
	}
	return meta, nil
}

// Versions returns an iterator over every stored version of the object with the
// specified ID, from the newest version to the oldest. Tombstones and destroy markers
// are included. After a destroy, only the destroy marker and any later versions remain.
//
// The iterator is empty, without an error, if the object has no stored versions; use
// Has to tell a missing object apart. Next moves to older versions and Prev to newer
// ones (see iterator.Versions). The iterator must be released before the transaction
// ends.
func (c *Collection) Versions(id ulid.ULID) iterator.Iterator {
	// Iterator.Versions expects an unpositioned cursor, so First() is not called here.
	return iterator.Versions(c.bkt.Cursor(), id)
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

// Destroy an object by removing its whole version history and writing a destroy marker
// in its place, in the same transaction. The destroy marker is a tombstone version with
// no data that is flagged as destroyed (see metadata.Metadata.Destroy); it is the next
// version after the latest version of the object, and the latest version is its parent.
// The marker is kept so that the destroy replicates and older versions of the object
// held by peers cannot come back. Use Destroy to free space or to remove data that
// must not be kept; use Delete to keep the version history.
//
// Destroy works on a live or a deleted object. ErrNotFound is returned if the object
// has no stored version or if it has already been destroyed (its latest version is a
// destroy marker).
//
// After a destroy, the object can be created again (see Create), which writes the next
// version after the destroy marker. The versions removed by the destroy cannot be
// restored; Restore returns ErrVersionNotFound for them.
//
// Edge case: if an object is destroyed on one replica while it is concurrently updated
// on another and the update wins under last-writer-wins, the object survives, but the
// replica that destroyed it has already removed its history and holds only the
// versions from the update onward. This matches the edge case documented for
// Store.Drop. To avoid it, destroy objects in quorum or on the highest priority
// replica.
//
// The object's index entries are removed in the same transaction, since a destroyed
// object has no index entries.
func (c *Collection) Destroy(id ulid.ULID) (err error) {
	if err = c.checkWritable(); err != nil {
		return err
	}

	var meta *metadata.Metadata
	if meta, err = c.latestStored(id); err != nil {
		return err
	}

	if meta == nil || meta.IsDestroyed() {
		return errors.ErrNotFound
	}

	meta.Destroy(c.pid, c.region)
	if err = c.removeVersions(meta); err != nil {
		return err
	}
	return c.put(meta, nil)
}

// Removes the index entries of the object and deletes every stored version of it, so
// that only the destroy marker in marker is stored after it. The entries are removed
// first, because they are computed from the latest stored version, which is deleted
// below.
func (c *Collection) removeVersions(marker *metadata.Metadata) (err error) {
	id := marker.ObjectID

	// Remove the index entries while the latest version they were computed from is
	// still stored; the destroy marker then has no entries to change.
	if _, err = c.updateIndexes(marker, nil, false); err != nil {
		return err
	}

	// Collect the keys of every stored version before deleting them; deleting while
	// iterating with a bbolt cursor can skip keys. The keys are copied because they
	// point into the bbolt memory map. Nested buckets (nil values) are not versions.
	var versions [][]byte
	cursor := c.bkt.Cursor()
	for k, v := cursor.Seek(id[:]); k != nil && bytes.HasPrefix(k, id[:]); k, v = cursor.Next() {
		if v != nil && keys.Key(k).Check() == nil {
			versions = append(versions, bytes.Clone(k))
		}
	}

	for _, key := range versions {
		if err = c.bkt.Delete(key); err != nil {
			return fmt.Errorf("could not delete a version of object %s: %w", id, err)
		}
	}
	return nil
}

//===========================================================================
// Collection Helper Methods
//===========================================================================

// Returns the stored bytes of the latest version of the object, or of the specified
// version if version is not nil (see Retrieve for the errors returned). The bytes point
// into the bbolt memory map and are only valid until the transaction ends; callers
// must copy or decode them before then.
func (c *Collection) lookup(id ulid.ULID, version *lamport.Scalar) (object.Object, error) {
	if version == nil {
		key, data := latestVersion(c.bkt, id)
		if key == nil {
			return nil, errors.ErrNotFound
		}

		obj := object.Object(data)
		if obj.Tombstone() {
			return nil, errors.ErrDeleted
		}
		return obj, nil
	}

	if data := c.bkt.Get(keys.New(id, version)); data != nil {
		return object.Object(data), nil
	}

	// Distinguish an object that has never been stored from a missing version.
	if key, _ := latestVersion(c.bkt, id); key == nil {
		return nil, errors.ErrNotFound
	}
	return nil, errors.ErrVersionNotFound
}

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

// Updates the collection's indexes and stores the object under the key of its object
// ID and version. The key is built from the metadata rather than with meta.Key(),
// which caches the key and would return a stale key if the caller reused the metadata.
// If the indexes reject the object (see updateIndexes), nothing is written.
func (c *Collection) put(meta *metadata.Metadata, data []byte) error {
	_, err := c.putVersion(meta, data, false)
	return err
}

// Like put, but with replicated set a UNIQUE conflict is resolved and returned rather
// than rejected (see updateIndexes).
func (c *Collection) putVersion(meta *metadata.Metadata, data []byte, replicated bool) (conflicts []Conflict, err error) {
	if conflicts, err = c.updateIndexes(meta, data, replicated); err != nil {
		return nil, err
	}

	var obj object.Object
	if obj, err = object.Marshal(meta, data); err != nil {
		return nil, fmt.Errorf("could not marshal object %s: %w", meta.ObjectID, err)
	}

	if err = c.bkt.Put(keys.New(meta.ObjectID, &meta.Version.Scalar), obj); err != nil {
		return nil, fmt.Errorf("could not store object %s: %w", meta.ObjectID, err)
	}
	return conflicts, nil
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
// if the identifier is not valid (e.g. zero valued or not a collection name). A name
// is returned in its canonical form (see metadata.CanonicalName).
// NOTE: this method will not return a system collection ID or name.
func collectionIdentifier(identifier any) (id ulid.ULID, name string, err error) {
	switch v := identifier.(type) {
	case string:
		name = metadata.CanonicalName(v)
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
