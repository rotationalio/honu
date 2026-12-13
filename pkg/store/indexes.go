package store

import (
	"bytes"
	"fmt"
	"strings"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

//===========================================================================
// Index Lookups
//===========================================================================

// Lookup returns the IDs of the live objects whose field has the value in the named
// index, in object ID order. The value must have the Go type of the index's field type
// (see index.EncodeKey), such as int64 for an INT field. ErrNoIndex is returned if the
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

	var key []byte
	if key, err = index.EncodeKey(idx.Field.Type, value); err != nil {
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

	var key []byte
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

	var startKey, endKey []byte
	if start != nil {
		if startKey, err = index.EncodeKey(idx.Field.Type, start); err != nil {
			return nil, errors.Index(name, errors.ErrIndexLookup, err)
		}
	}

	if end != nil {
		if endKey, err = index.EncodeKey(idx.Field.Type, end); err != nil {
			return nil, errors.Index(name, errors.ErrIndexLookup, err)
		}
	}
	return bkt.Range(startKey, endKey)
}

// Returns the index with the name and its entries.
func (c *Collection) openIndex(name string) (*metadata.Index, *index.Bucket, error) {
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

// The entries that a write adds to and removes from one index.
type indexChange struct {
	bkt     *index.Bucket
	added   [][]byte
	removed [][]byte
}

// Updates the index entries of the object from its latest stored version to the new
// version in meta, which must be called before the new version is stored. A tombstone
// (including a destroy marker) has no entries, so writing one removes the object's
// entries.
//
// Every index is checked before any entry is changed, so a rejected write leaves the
// indexes unchanged. ErrUnindexableMIME is returned if the new version is not JSON or
// msgpack and ErrUnindexableDocument if it cannot be parsed. An IndexError wrapping
// ErrUnindexableDocument is returned if a value cannot be indexed as its field type,
// and one wrapping ErrUniqueConflict if another object already has a value of a unique
// index.
func (c *Collection) updateIndexes(meta *metadata.Metadata, data []byte) (err error) {
	if len(c.Indexes) == 0 {
		return nil
	}

	var prev, next *index.Document
	if prev, err = c.latestDocument(meta.ObjectID); err != nil {
		return err
	}

	if !meta.IsTombstone() {
		// These errors are about the whole document rather than one of the indexes.
		if next, err = index.ParseDocument(meta.MIME, data); err != nil {
			if errors.Is(err, index.ErrUnindexableMIME) {
				return errors.Fmt("%w: %w", errors.ErrUnindexableMIME, err)
			}
			return errors.Fmt("%w: %w", errors.ErrUnindexableDocument, err)
		}
	}

	changes := make([]indexChange, 0, len(c.Indexes))
	for _, idx := range c.Indexes {
		change := indexChange{}
		if change.bkt, err = c.indexBucket(idx); err != nil {
			return err
		}

		// The previous version was indexed when it was written, so failing to compute
		// its keys means that the collection is corrupt, not that the write is invalid.
		var oldKeys, newKeys [][]byte
		if prev != nil {
			if oldKeys, err = prev.Keys(idx.Field); err != nil {
				return errors.Fmt("%w: index %q of object %s: %w", errors.ErrRepairCollection, idx.Name, meta.ObjectID, err)
			}
		}

		if next != nil {
			if newKeys, err = next.Keys(idx.Field); err != nil {
				return errors.Index(idx.Name, errors.ErrUnindexableDocument, err)
			}
		}

		change.added, change.removed = diffKeys(oldKeys, newKeys)
		for _, key := range change.added {
			if change.bkt.Conflicts(key, meta.ObjectID) {
				return errors.Index(idx.Name, errors.ErrUniqueConflict, index.ErrUniqueViolation)
			}
		}
		changes = append(changes, change)
	}

	// Removals come first so that a key the write moves between two of the object's
	// array elements is never briefly held twice.
	for _, change := range changes {
		for _, key := range change.removed {
			if err = change.bkt.Delete(key, meta.ObjectID); err != nil {
				return fmt.Errorf("could not delete index entry of object %s: %w", meta.ObjectID, err)
			}
		}

		for _, key := range change.added {
			if err = change.bkt.Put(key, meta.ObjectID); err != nil {
				return fmt.Errorf("could not add index entry of object %s: %w", meta.ObjectID, err)
			}
		}
	}
	return nil
}

// Returns the parsed document of the latest stored version of the object, or nil if
// the object has no stored version or its latest version is a tombstone, since a
// tombstone has no index entries.
func (c *Collection) latestDocument(id ulid.ULID) (doc *index.Document, err error) {
	key, value := latestVersion(c.bkt, id)
	if key == nil {
		return nil, nil
	}

	obj := object.Object(value)
	if obj.Tombstone() {
		return nil, nil
	}

	var (
		meta *metadata.Metadata
		data []byte
	)

	if meta, err = obj.Metadata(); err != nil {
		return nil, fmt.Errorf("could not decode object %s: %w", id, err)
	}

	if data, err = obj.Data(); err != nil {
		return nil, fmt.Errorf("could not decode object %s: %w", id, err)
	}

	if doc, err = index.ParseDocument(meta.MIME, data); err != nil {
		return nil, errors.Fmt("%w: object %s: %w", errors.ErrRepairCollection, id, err)
	}
	return doc, nil
}

// Returns the keys in next that are not in prev and the keys in prev that are not in
// next. Both lists must be sorted without duplicates, as Document.Keys returns them.
func diffKeys(prev, next [][]byte) (added, removed [][]byte) {
	i, j := 0, 0
	for i < len(prev) && j < len(next) {
		switch bytes.Compare(prev[i], next[j]) {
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

// Validates the indexes of a new collection and sets their IDs, which are derived from
// the collection ID and the index name (see IndexID); IDs set by the caller are
// replaced. Only UNIQUE and INDEX indexes are supported, each index must have a valid
// name that no other index of the collection has, and its field must have a dot path
// name and a type that can be indexed.
func prepareIndexes(collectionID ulid.ULID, indexes []*metadata.Index) (err error) {
	names := make(map[string]struct{}, len(indexes))
	for _, idx := range indexes {
		if idx == nil {
			return errors.ErrIndexField
		}

		if err = metadata.ValidateName(idx.Name); err != nil {
			return err
		}

		if _, ok := names[idx.Name]; ok {
			return errors.Fmt("%w: %q", errors.ErrDuplicateIndex, idx.Name)
		}
		names[idx.Name] = struct{}{}

		if idx.Type != metadata.UNIQUE && idx.Type != metadata.INDEX {
			return errors.Fmt("%w: index %q is %s", errors.ErrIndexType, idx.Name, idx.Type)
		}

		if err = validateIndexField(idx.Field); err != nil {
			return errors.Fmt("%w: index %q", err, idx.Name)
		}

		idx.ID = IndexID(collectionID, idx.Name)
	}
	return nil
}

// Returns ErrIndexField unless the field has a name of non-empty keys separated by
// dots and a type that can be indexed.
func validateIndexField(field *metadata.Field) error {
	if field == nil || field.Name == "" {
		return errors.ErrIndexField
	}

	for part := range strings.SplitSeq(field.Name, ".") {
		if part == "" {
			return errors.ErrIndexField
		}
	}

	// Index keys are only defined for these field types (see index.EncodeKey).
	switch field.Type {
	case metadata.StringField, metadata.BlobField, metadata.ULIDField, metadata.UUIDField,
		metadata.IntField, metadata.UIntField, metadata.FloatField, metadata.TimeField,
		metadata.BoolField:
		return nil
	default:
		return errors.ErrIndexField
	}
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
