package index

import (
	"bytes"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/ulid"
)

// Bucket stores the entries of one index in a bbolt bucket and looks objects up by the
// keys of their values (see EncodeIndexKey and EncodePrefix). A UNIQUE index stores each key
// with the ID of the one object that has it. An INDEX stores the key followed by the
// object ID for every object that has it, so that many objects can share a value and
// the entries of a value are ordered by object ID.
//
// A Bucket is only valid for the transaction its bbolt bucket belongs to, and writes
// require a writable transaction. Lookups return object IDs in key order, then in
// object ID order.
type Bucket struct {
	bkt    *bbolt.Bucket
	unique bool
}

// OpenBucket returns the index of the type stored in the bbolt bucket.
// ErrUnsupportedIndexType is returned for index types other than UNIQUE and INDEX.
func OpenBucket(bkt *bbolt.Bucket, indexType metadata.IndexType) (*Bucket, error) {
	switch indexType {
	case metadata.UNIQUE:
		return &Bucket{bkt: bkt, unique: true}, nil
	case metadata.INDEX:
		return &Bucket{bkt: bkt}, nil
	default:
		return nil, errors.Fmt("%w: %s", ErrUnsupportedIndexType, indexType)
	}
}

// Conflicts reports whether adding the key for the object would violate a UNIQUE index
// because a different object already has the key. It is always false for an INDEX.
// Check every key of a write before putting any of them, so that a rejected write
// changes nothing.
func (b *Bucket) Conflicts(key []byte, oid ulid.ULID) bool {
	if !b.unique {
		return false
	}

	existing := b.bkt.Get(key)
	return existing != nil && !bytes.Equal(existing, oid[:])
}

// Put adds the entry for the object's key. Putting an entry that already exists does
// nothing. ErrUniqueViolation is returned, and nothing is written, if a UNIQUE index
// already has the key for a different object.
func (b *Bucket) Put(key []byte, oid ulid.ULID) error {
	if b.Conflicts(key, oid) {
		return ErrUniqueViolation
	}
	return b.bkt.Put(b.entry(key, oid), oid.Bytes())
}

// Delete removes the entry for the object's key. Deleting an entry that does not exist
// does nothing; in a UNIQUE index, the entry of a different object with the key is kept.
func (b *Bucket) Delete(key []byte, oid ulid.ULID) error {
	if b.unique {
		if existing := b.bkt.Get(key); existing == nil || !bytes.Equal(existing, oid[:]) {
			return nil
		}
	}
	return b.bkt.Delete(b.entry(key, oid))
}

// Exact returns the objects that have the key. Exact, Prefix, and Range return every
// matching object ID in one slice, copied out of the bbolt memory map, rather than a
// cursor over the index.
func (b *Bucket) Exact(key []byte) ([]ulid.ULID, error) {
	if b.unique {
		value := b.bkt.Get(key)
		if value == nil {
			return nil, nil
		}

		oid, err := parseObjectID(value)
		if err != nil {
			return nil, err
		}
		return []ulid.ULID{oid}, nil
	}

	// Keys are self-delimiting, so the entries of exactly this key are the ones that it
	// prefixes: no other key of the same field type starts with it.
	return b.Prefix(key)
}

// Prefix returns the objects whose keys start with the prefix (see EncodePrefix).
func (b *Bucket) Prefix(prefix []byte) (oids []ulid.ULID, err error) {
	cursor := b.bkt.Cursor()
	for k, v := cursor.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, v = cursor.Next() {
		if oids, err = appendObjectID(oids, v); err != nil {
			return nil, err
		}
	}
	return oids, nil
}

// Range returns the objects whose keys are at least start and less than end. A nil
// start begins at the first key and a nil end continues to the last key.
func (b *Bucket) Range(start, end []byte) (oids []ulid.ULID, err error) {
	cursor := b.bkt.Cursor()

	var k, v []byte
	if start == nil {
		k, v = cursor.First()
	} else {
		k, v = cursor.Seek(start)
	}

	// An INDEX entry is its key followed by an object ID. Because keys are
	// self-delimiting, an entry sorts before end exactly when its key does.
	for ; k != nil && (end == nil || bytes.Compare(k, end) < 0); k, v = cursor.Next() {
		if oids, err = appendObjectID(oids, v); err != nil {
			return nil, err
		}
	}
	return oids, nil
}

// Returns the bbolt key of the entry for the object's key.
func (b *Bucket) entry(key []byte, oid ulid.ULID) []byte {
	if b.unique {
		return key
	}

	entry := make([]byte, 0, len(key)+len(oid))
	entry = append(entry, key...)
	return append(entry, oid[:]...)
}

// Appends the object ID stored as an entry's value. Nested buckets, which have nil
// values, are not entries and are skipped.
func appendObjectID(oids []ulid.ULID, value []byte) ([]ulid.ULID, error) {
	if value == nil {
		return oids, nil
	}

	oid, err := parseObjectID(value)
	if err != nil {
		return nil, err
	}
	return append(oids, oid), nil
}

// Copies the object ID out of an entry's value, which points into the bbolt memory map.
func parseObjectID(value []byte) (oid ulid.ULID, err error) {
	if len(value) != len(oid) {
		return oid, errors.Fmt("%w: value is %d bytes", ErrCorruptEntry, len(value))
	}
	copy(oid[:], value)
	return oid, nil
}
