package iterator

import (
	"bytes"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// Versions returns an iterator over every stored version of one object, from the newest
// version to the oldest, including tombstones and destroy markers. Nested buckets and
// keys that are not version keys are skipped, and the iterator is empty if the object
// has no stored versions.
//
// The iteration order is newest first: First moves to the newest version and Last to
// the oldest, Next moves to the next older version and Prev to the next newer version.
// If Next is the first call the iterator moves to the newest version, and if Prev is
// the first call it moves to the oldest version. Seek moves to the version with the
// given key or, if there is no such version, to the newest version that is older.
//
// The iterator expects an unpositioned cursor and must not be used after the
// transaction that the cursor belongs to ends.
func Versions(cursor *bbolt.Cursor, oid ulid.ULID) Iterator {
	return &versions{cursor: cursor, oid: oid}
}

// versions implements the Versions iterator. The key and value are the current version
// of the object, or nil if the iterator is not positioned on a version.
type versions struct {
	cursor  *bbolt.Cursor
	oid     ulid.ULID
	started bool
	key     []byte
	value   []byte
}

var _ Iterator = (*versions)(nil)

func (i *versions) Key() keys.Key {
	if len(i.key) != 0 {
		return keys.Key(bytes.Clone(i.key))
	}
	return nil
}

func (i *versions) Object() object.Object {
	if len(i.value) != 0 {
		return object.Object(bytes.Clone(i.value))
	}
	return nil
}

// Error always returns nil: skipping keys that are not versions is not an error.
func (i *versions) Error() error {
	return nil
}

// Seek moves the iterator to the version with the given key or, if the object has no
// such version, to the newest version that is older than the key. A key that sorts
// after every version of the object moves to the newest version.
func (i *versions) Seek(key []byte) bool {
	if i.released() {
		return false
	}

	// A key after every version of the object moves to the newest version; stepping
	// back from the cursor would reach the versions of later objects first.
	if limit := keys.New(i.oid, nil).ObjectLimit(); limit != nil && bytes.Compare(key, limit) >= 0 {
		return i.First()
	}

	i.started = true
	k, v := i.cursor.Seek(key)
	switch {
	case k == nil:
		k, v = i.cursor.Last()
	case !bytes.Equal(k, key):
		k, v = i.cursor.Prev()
	}
	return i.older(k, v)
}

// Next moves the iterator to the next older version. If Next is the first call, the
// iterator moves to the newest version.
func (i *versions) Next() bool {
	if i.released() {
		return false
	}

	if !i.started {
		return i.First()
	}

	// Once exhausted, the iterator stays exhausted.
	if i.key == nil {
		return false
	}
	return i.older(i.cursor.Prev())
}

// Prev moves the iterator to the next newer version. If Prev is the first call, the
// iterator moves to the oldest version.
func (i *versions) Prev() bool {
	if i.released() {
		return false
	}

	if !i.started {
		return i.Last()
	}

	// Once exhausted, the iterator stays exhausted.
	if i.key == nil {
		return false
	}
	return i.newer(i.cursor.Next())
}

// First moves the iterator to the newest version of the object.
func (i *versions) First() bool {
	if i.released() {
		return false
	}

	i.started = true
	return i.older(seekLastOf(i.cursor, i.oid[:]))
}

// Last moves the iterator to the oldest version of the object.
func (i *versions) Last() bool {
	if i.released() {
		return false
	}

	i.started = true
	return i.newer(i.cursor.Seek(i.oid[:]))
}

func (i *versions) Release() {
	i.cursor = nil
	i.key, i.value = nil, nil
}

func (i *versions) released() bool {
	return i.cursor == nil
}

// Moves backward in key order (to older versions) from the cursor position k, v to the
// first version of the object, and positions the iterator on it.
func (i *versions) older(k, v []byte) bool {
	for ; k != nil && bytes.HasPrefix(k, i.oid[:]); k, v = i.cursor.Prev() {
		if isVersion(k, v) {
			i.key, i.value = k, v
			return true
		}
	}

	i.key, i.value = nil, nil
	return false
}

// Moves forward in key order (to newer versions) from the cursor position k, v to the
// first version of the object, and positions the iterator on it.
func (i *versions) newer(k, v []byte) bool {
	for ; k != nil && bytes.HasPrefix(k, i.oid[:]); k, v = i.cursor.Next() {
		if isVersion(k, v) {
			i.key, i.value = k, v
			return true
		}
	}

	i.key, i.value = nil, nil
	return false
}
