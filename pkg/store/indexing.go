package store

import (
	"bytes"
	"fmt"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

//===========================================================================
// Index Lookups
//===========================================================================

// Lookup returns the IDs of the live objects whose field has the value in the named
// index, in object ID order. The value must have the Go type of the index's field type
// (see index.EncodeIndexKey), such as int64 for an INT field. ErrNoIndex is returned if the
// collection has no index with the name, and an IndexError wrapping ErrIndexLookup if
// the value cannot be used with the index.
//
// The lookup methods read every matching object ID into memory before they return,
// rather than returning a cursor over the index. A query then reads the objects from
// the collection bucket one ID at a time (see Query), so it never moves cursors on the
// index bucket and its parent collection bucket at the same time. An ID is 16 bytes,
// so even a lookup that matches hundreds of thousands of objects holds a few megabytes:
// 100,000 IDs are 1.6 MB.
func (c *Collection) Lookup(name string, value any) ([]ulid.ULID, error) {
	idx, bkt, err := c.openIndex(name)
	if err != nil {
		return nil, err
	}

	var key keys.Index
	if key, err = index.EncodeIndexKey(idx.Field.Type, value); err != nil {
		return nil, errors.Index(name, errors.ErrIndexLookup, err)
	}
	return bkt.Exact(key)
}

// LookupPrefix returns the IDs of the live objects whose field starts with the prefix
// in the named index, in value order. Only STRING and BLOB fields support prefix
// lookups, with a string or []byte prefix. Like Lookup, it reads every matching ID
// into memory, and it returns the same errors.
func (c *Collection) LookupPrefix(name string, prefix any) ([]ulid.ULID, error) {
	idx, bkt, err := c.openIndex(name)
	if err != nil {
		return nil, err
	}

	var key keys.Index
	if key, err = index.EncodePrefix(idx.Field.Type, prefix); err != nil {
		return nil, errors.Index(name, errors.ErrIndexLookup, err)
	}
	return bkt.Prefix(key)
}

// LookupRange returns the IDs of the live objects whose field is at least start and
// less than end in the named index, in value order. A nil start or end leaves that end
// of the range open, so a range with neither reads every ID in the index. Like Lookup,
// it reads every matching ID into memory, and it returns the same errors.
func (c *Collection) LookupRange(name string, start, end any) ([]ulid.ULID, error) {
	idx, bkt, err := c.openIndex(name)
	if err != nil {
		return nil, err
	}

	var startKey, endKey keys.Index
	if start != nil {
		if startKey, err = index.EncodeIndexKey(idx.Field.Type, start); err != nil {
			return nil, errors.Index(name, errors.ErrIndexLookup, err)
		}
	}

	if end != nil {
		if endKey, err = index.EncodeIndexKey(idx.Field.Type, end); err != nil {
			return nil, errors.Index(name, errors.ErrIndexLookup, err)
		}
	}
	return bkt.Range(startKey, endKey)
}

// Returns the index with the name, which matches without regard to case, and its
// entries.
func (c *Collection) openIndex(name string) (*metadata.Index, *index.Bucket, error) {
	name = metadata.CanonicalName(name)
	for _, idx := range c.Indexes {
		if idx.Name == name {
			bkt, err := c.indexBucket(idx)
			return idx, bkt, err
		}
	}
	return nil, nil, errors.ErrNoIndex
}

// Returns the entries of the index, which are stored in a bucket nested in the
// collection bucket. ErrRepairCollection is returned if the bucket is missing or the
// index cannot be opened, since indexes are validated when the collection is created.
func (c *Collection) indexBucket(idx *metadata.Index) (*index.Bucket, error) {
	bkt := c.bkt.Bucket(idx.ID[:])
	if bkt == nil {
		return nil, errors.Fmt("%w: missing bucket of index %q", errors.ErrRepairCollection, idx.Name)
	}

	entries, err := index.OpenBucket(bkt, idx.Type)
	if err != nil {
		return nil, errors.Fmt("%w: index %q: %w", errors.ErrRepairCollection, idx.Name, err)
	}
	return entries, nil
}

//===========================================================================
// Index Maintenance
//===========================================================================

// An entry of an index: the key of an object's value in the index.
type indexEntry struct {
	key keys.Index
	oid ulid.ULID
}

// The entries that a write adds to and removes from one index.
type indexChange struct {
	bkt       *index.Bucket
	added     []keys.Index
	removed   []keys.Index
	displaced []indexEntry // entries of other objects that a replicated write takes over
}

// Updates the index entries of the object from its latest stored version to the new
// version in meta, which must be called before the new version is stored. A tombstone
// (including a destroy marker) has no entries, so writing one removes the object's
// entries.
//
// ErrUnindexableMIME is returned if the new version is not JSON or msgpack and
// ErrUnindexableDocument if it cannot be parsed. See writeIndexes for the other errors
// and for conflicts.
func (c *Collection) updateIndexes(meta *metadata.Metadata, data []byte, replicated bool) (conflicts []Conflict, err error) {
	if len(c.Indexes) == 0 {
		return nil, nil
	}

	var prev, next index.Document
	if prev, err = c.latestDocument(meta.ObjectID); err != nil {
		return nil, err
	}

	if !meta.IsTombstone() {
		// These errors are about the whole document rather than one of the indexes.
		if next, err = index.ParseDocument(meta.MIME, data); err != nil {
			if errors.Is(err, index.ErrUnindexableMIME) {
				return nil, errors.Fmt("%w: %w", errors.ErrUnindexableMIME, err)
			}
			return nil, errors.Fmt("%w: %w", errors.ErrUnindexableDocument, err)
		}
	}

	return c.writeIndexes(meta.ObjectID, &meta.Version.Scalar, prev, next, replicated)
}

// Changes the index entries of the object from those of the previous document to those
// of the next one, whose version is scalar. The previous document is nil if the object
// has no entries, and the next one is nil if the new version is a tombstone.
//
// Every index is checked before any entry is changed, so a rejected write leaves the
// indexes unchanged. An IndexError wrapping ErrUnindexableDocument is returned if a
// value of the next document cannot be indexed as its field type.
//
// If another object already has a value of a unique index, a local write (replicated
// false) is rejected with an IndexError wrapping ErrUniqueConflict. A replicated write
// is not rejected: the version with the later scalar keeps the entry (see
// resolveConflict), and each such conflict is returned.
func (c *Collection) writeIndexes(oid ulid.ULID, scalar *lamport.Scalar, prev, next index.Document, replicated bool) (conflicts []Conflict, err error) {
	changes := make([]indexChange, 0, len(c.Indexes))
	for _, idx := range c.Indexes {
		change := indexChange{}
		if change.bkt, err = c.indexBucket(idx); err != nil {
			return nil, err
		}

		// The previous version was indexed when it was written, so failing to compute
		// its keys means that the collection is corrupt, not that the write is invalid.
		var oldKeys, newKeys []keys.Index
		if prev != nil {
			if oldKeys, err = prev.IndexKeys(idx.Field); err != nil {
				return nil, errors.Fmt("%w: index %q of object %s: %w", errors.ErrRepairCollection, idx.Name, oid, err)
			}
		}

		if next != nil {
			if newKeys, err = next.IndexKeys(idx.Field); err != nil {
				return nil, errors.Index(idx.Name, errors.ErrUnindexableDocument, err)
			}
		}

		// Only the keys that the new version no longer has are removed. Every new key is
		// checked and put, even one the object already has, so that an object that lost a
		// unique value to another object (see Conflict) is checked again when it is written.
		_, change.removed = diffKeys(oldKeys, newKeys)
		for _, key := range newKeys {
			if !change.bkt.Conflicts(key, oid) {
				change.added = append(change.added, key)
				continue
			}

			if !replicated {
				return nil, errors.Index(idx.Name, errors.ErrUniqueConflict, index.ErrUniqueViolation)
			}

			var conflict Conflict
			if conflict, err = c.resolveConflict(idx, change.bkt, key, oid, scalar); err != nil {
				return nil, err
			}

			conflicts = append(conflicts, conflict)
			if conflict.Replicated {
				change.displaced = append(change.displaced, indexEntry{key: key, oid: conflict.Loser})
				change.added = append(change.added, key)
			}
		}
		changes = append(changes, change)
	}

	// Removals and displacements come first so that a key the write moves between two of
	// the object's array elements is never briefly held twice, and so that a unique key
	// is free before the object that takes it is put.
	for _, change := range changes {
		for _, key := range change.removed {
			if err = change.bkt.Delete(key, oid); err != nil {
				return nil, fmt.Errorf("could not delete index entry of object %s: %w", oid, err)
			}
		}

		for _, entry := range change.displaced {
			if err = change.bkt.Delete(entry.key, entry.oid); err != nil {
				return nil, fmt.Errorf("could not delete index entry of object %s: %w", entry.oid, err)
			}
		}

		for _, key := range change.added {
			if err = change.bkt.Put(key, oid); err != nil {
				return nil, fmt.Errorf("could not add index entry of object %s: %w", oid, err)
			}
		}
	}
	return conflicts, nil
}

// Decides which of two objects keeps the entry of a unique index key that a replicated
// version (meta) shares with the object that holds it. The version with the later scalar
// wins, as ordered by lamport.Compare. If the scalars are equal, which happens when two
// objects are created with the same version and process ID, the larger object ID wins,
// so that every replica makes the same choice. Nothing is written.
func (c *Collection) resolveConflict(idx *metadata.Index, bkt *index.Bucket, key keys.Index, oid ulid.ULID, scalar *lamport.Scalar) (conflict Conflict, err error) {
	var holders []ulid.ULID
	if holders, err = bkt.Exact(key); err != nil {
		return conflict, errors.Fmt("%w: index %q: %w", errors.ErrRepairCollection, idx.Name, err)
	}

	// A unique key has exactly one entry, so a conflict always has one holder.
	if len(holders) != 1 {
		return conflict, errors.Fmt("%w: index %q has %d entries for a unique key, expected 1", errors.ErrRepairCollection, idx.Name, len(holders))
	}
	holder := holders[0]

	var (
		held     *metadata.Version
		document func() (index.Document, error)
	)

	if held, document, err = c.latestLive(holder); err != nil {
		return conflict, err
	}

	// An index entry always belongs to the latest live version of its object.
	if document == nil {
		return conflict, errors.Fmt("%w: index %q entry of object %s has no live version", errors.ErrRepairCollection, idx.Name, holder)
	}

	cmp := lamport.Compare(scalar, &held.Scalar)
	if cmp == 0 {
		cmp = bytes.Compare(oid[:], holder[:])
	}

	conflict = Conflict{Index: idx.Name, Winner: holder, Loser: oid}
	if cmp > 0 {
		conflict.Winner, conflict.Loser, conflict.Replicated = oid, holder, true
	}
	return conflict, nil
}

// Returns the document of the latest stored version of the object, or nil if the
// object has no stored version or its latest version is a tombstone, since a tombstone
// has no index entries.
func (c *Collection) latestDocument(id ulid.ULID) (doc index.Document, err error) {
	var document func() (index.Document, error)
	if _, document, err = c.latestLive(id); err != nil || document == nil {
		return nil, err
	}

	if doc, err = document(); err != nil {
		return nil, errors.Fmt("%w: object %s: %w", errors.ErrRepairCollection, id, err)
	}
	return doc, nil
}

// Returns the version of the latest stored version of the object or system record, and
// a function that returns its document, which is only parsed when it is called. The
// function is nil if nothing is stored or the latest version is a tombstone. The
// version and document are only valid until the transaction ends.
func (c *Collection) latestLive(id ulid.ULID) (version *metadata.Version, document func() (index.Document, error), err error) {
	if c.newRecord != nil {
		return c.latestRecord(id)
	}

	var (
		meta *metadata.Metadata
		data []byte
	)

	if meta, data, err = c.latestData(id); err != nil || meta == nil {
		return nil, nil, err
	}

	document = func() (index.Document, error) {
		return index.ParseDocument(meta.MIME, data)
	}
	return meta.Version, document, nil
}

// Returns the metadata and document of the latest stored version of the object, or
// nil metadata if the object has no stored version or its latest version is a
// tombstone.
func (c *Collection) latestData(id ulid.ULID) (meta *metadata.Metadata, data []byte, err error) {
	key, value := latestVersion(c.bkt, id)
	if key == nil {
		return nil, nil, nil
	}

	obj := object.Object(value)
	if obj.Tombstone() {
		return nil, nil, nil
	}

	if meta, err = obj.Metadata(); err != nil {
		return nil, nil, fmt.Errorf("could not decode object %s: %w", id, err)
	}

	if data, err = obj.Data(); err != nil {
		return nil, nil, fmt.Errorf("could not decode object %s: %w", id, err)
	}
	return meta, data, nil
}

// Returns the keys in next that are not in prev and the keys in prev that are not in
// next. Both lists must be sorted without duplicates, as Document.IndexKeys returns them.
func diffKeys(prev, next []keys.Index) (added, removed []keys.Index) {
	i, j := 0, 0
	for i < len(prev) && j < len(next) {
		switch prev[i].Compare(next[j]) {
		case -1:
			removed = append(removed, prev[i])
			i++
		case 1:
			added = append(added, next[j])
			j++
		default:
			i++
			j++
		}
	}

	removed = append(removed, prev[i:]...)
	added = append(added, next[j:]...)
	return added, removed
}

//===========================================================================
// Index Definitions
//===========================================================================

// Sets the IDs of the indexes of a new collection, which are derived from the
// collection ID and the index name (see IndexID); IDs set by the caller are replaced.
// The indexes must already be validated (see metadata.Collection.Validate).
func setIndexIDs(collectionID ulid.ULID, indexes []*metadata.Index) {
	for _, idx := range indexes {
		idx.ID = IndexID(collectionID, idx.Name)
	}
}

// Adds the entries of every live object in the collection to the bucket of the index,
// which must be empty, from the latest version of each object. The whole collection is
// checked as it is read, so the caller must discard the bucket if an error is returned
// (by rolling back the transaction).
//
// An IndexError names the index and the object that cannot be indexed: one wrapping
// ErrUnindexableMIME or ErrUnindexableDocument if the document is not JSON or msgpack
// or a value cannot be indexed as the field type, and one wrapping ErrUniqueConflict if
// two objects have the same value of a unique index.
func (c *Collection) backfill(idx *metadata.Index) (err error) {
	var entries *index.Bucket
	if entries, err = c.indexBucket(idx); err != nil {
		return err
	}

	// The IDs are read before any entry is written, so that the index bucket is never
	// written while a cursor moves over its parent collection bucket.
	var oids []ulid.ULID
	if oids, err = c.indexableIDs(); err != nil {
		return fmt.Errorf("could not list the objects of collection %s: %w", c.Name, err)
	}

	for _, oid := range oids {
		var (
			document  func() (index.Document, error)
			doc       index.Document
			entryKeys []keys.Index
		)

		if _, document, err = c.latestLive(oid); err != nil {
			return err
		}

		// A system record that was deleted has no entries.
		if document == nil {
			continue
		}

		if doc, err = document(); err != nil {
			if errors.Is(err, index.ErrUnindexableMIME) {
				return errors.Index(idx.Name, errors.ErrUnindexableMIME, errors.Fmt("object %s: %w", oid, err))
			}
			return errors.Index(idx.Name, errors.ErrUnindexableDocument, errors.Fmt("object %s: %w", oid, err))
		}

		if entryKeys, err = doc.IndexKeys(idx.Field); err != nil {
			return errors.Index(idx.Name, errors.ErrUnindexableDocument, errors.Fmt("object %s: %w", oid, err))
		}

		for _, key := range entryKeys {
			if entries.Conflicts(key, oid) {
				return errors.Index(idx.Name, errors.ErrUniqueConflict, errors.Fmt("object %s: %w", oid, index.ErrUniqueViolation))
			}

			if err = entries.Put(key, oid); err != nil {
				return fmt.Errorf("could not add index entry of object %s: %w", oid, err)
			}
		}
	}
	return nil
}

// Returns the IDs that may have index entries: the live objects of the collection, or
// every system record, including deleted ones.
func (c *Collection) indexableIDs() (oids []ulid.ULID, err error) {
	if c.newRecord != nil {
		err = eachLatest(c.bkt, func(id ulid.ULID, _ []byte) error {
			oids = append(oids, id)
			return nil
		})
		return oids, err
	}

	iter := c.List(nil)
	defer iter.Release()

	for iter.Next() {
		oids = append(oids, iter.Key().ObjectID())
	}
	return oids, iter.Error()
}

// Creates the buckets of the collection's indexes in the collection bucket.
func createIndexBuckets(bucket *bbolt.Bucket, info *metadata.Collection) error {
	for _, idx := range info.Indexes {
		if _, err := bucket.CreateBucketIfNotExists(idx.ID[:]); err != nil {
			return fmt.Errorf("could not create index %s in %s: %w", idx.Name, info.Name, err)
		}
	}
	return nil
}
