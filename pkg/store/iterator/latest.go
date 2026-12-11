package iterator

import (
	"bytes"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/honu/pkg/store/options"
	"go.rtnl.ai/ulid"
)

// The length of the object ID prefix of every version key.
const oidLen = len(ulid.ULID{})

// Latest returns an iterator over a bucket of object versions that yields only the
// latest version of each object, in object ID order. Nested buckets (such as indexes)
// and keys that are not version keys are skipped. By default objects whose latest
// version is a tombstone are skipped; see options.ListOptions to include them and to
// set where the iteration starts. A nil opts lists every live object.
//
// Moving between objects seeks past the versions of the current object rather than
// stepping through them, and the values of skipped versions are never decoded; only
// the version metadata of the latest version is decoded to check for tombstones.
//
// The iterator expects an unpositioned cursor and must not be used after the
// transaction that the cursor belongs to ends.
func Latest(cursor *bbolt.Cursor, opts *options.ListOptions) Iterator {
	// The options are copied so that changes by the caller do not affect the iterator.
	l := &latest{cursor: cursor}
	if opts != nil {
		l.opts = *opts
	}
	return l
}

// latest implements the Latest iterator. The key and value are the latest version of
// the current object, or nil if the iterator is not positioned on an object.
type latest struct {
	cursor  *bbolt.Cursor
	opts    options.ListOptions
	started bool
	key     []byte
	value   []byte
}

var _ Iterator = (*latest)(nil)

func (l *latest) Key() keys.Key {
	if len(l.key) != 0 {
		return keys.Key(bytes.Clone(l.key))
	}
	return nil
}

func (l *latest) Object() object.Object {
	if len(l.value) != 0 {
		return object.Object(bytes.Clone(l.value))
	}
	return nil
}

// Error always returns nil: skipping keys that are not versions is not an error.
func (l *latest) Error() error {
	return nil
}

// Seek moves the iterator to the first object whose latest version key is greater than
// or equal to the given key, so seeking to an object ID positions the iterator on that
// object if it is yielded, or on the next object that is.
func (l *latest) Seek(key []byte) bool {
	if l.released() {
		return false
	}

	l.started = true
	k, v := l.cursor.Seek(key)
	return l.forward(k, v)
}

// Next moves the iterator to the next object. If Next is the first call, the iterator
// moves to the first object, or to the first object at or after the start ID.
func (l *latest) Next() bool {
	if l.released() {
		return false
	}

	if !l.started {
		l.started = true
		if l.opts.Start.IsZero() {
			return l.forward(l.cursor.First())
		}
		return l.forward(l.cursor.Seek(l.opts.Start[:]))
	}

	// Once exhausted, the iterator stays exhausted.
	if l.key == nil {
		return false
	}

	limit := objectLimit(l.key)
	if limit == nil {
		return l.clear()
	}
	return l.forward(l.cursor.Seek(limit))
}

// Prev moves the iterator to the previous object. If Prev is the first call, the
// iterator moves to the last object, or to the last object at or before the start ID.
func (l *latest) Prev() bool {
	if l.released() {
		return false
	}

	if !l.started {
		l.started = true
		if l.opts.Start.IsZero() {
			return l.backward(l.cursor.Last())
		}
		return l.backward(l.after(l.opts.Start[:]))
	}

	// Once exhausted, the iterator stays exhausted.
	if l.key == nil {
		return false
	}
	return l.backward(l.before(l.key[:oidLen]))
}

// First moves the iterator to the first object, ignoring the start ID.
func (l *latest) First() bool {
	if l.released() {
		return false
	}

	l.started = true
	return l.forward(l.cursor.First())
}

// Last moves the iterator to the last object, ignoring the start ID.
func (l *latest) Last() bool {
	if l.released() {
		return false
	}

	l.started = true
	return l.backward(l.cursor.Last())
}

func (l *latest) Release() {
	l.cursor = nil
	l.key, l.value = nil, nil
}

func (l *latest) released() bool {
	return l.cursor == nil
}

// Moves forward from the cursor position k, v to the latest version of the first
// object that is yielded, and positions the iterator on it.
func (l *latest) forward(k, v []byte) bool {
	for k != nil {
		if !isVersion(k, v) {
			k, v = l.cursor.Next()
			continue
		}

		// Find the latest version of the object, then skip past its versions if it
		// is not yielded.
		k, v = l.latestOf(k[:oidLen])
		if l.include(v) {
			return l.set(k, v)
		}

		limit := objectLimit(k)
		if limit == nil {
			break
		}
		k, v = l.cursor.Seek(limit)
	}
	return l.clear()
}

// Moves backward from the cursor position k, v to the latest version of the first
// object that is yielded, and positions the iterator on it. The cursor position must
// be at or before the latest version of its object, which is true when the cursor is
// moved back from the versions of a later object.
func (l *latest) backward(k, v []byte) bool {
	for k != nil {
		if !isVersion(k, v) {
			k, v = l.cursor.Prev()
			continue
		}

		// The first version found moving backward is the latest version of its object.
		if l.include(v) {
			return l.set(k, v)
		}
		k, v = l.before(k[:oidLen])
	}
	return l.clear()
}

// Positions the cursor on the latest version key of the object with the given ID,
// which must have at least one version.
func (l *latest) latestOf(oid []byte) (k, v []byte) {
	k, v = l.after(oid)
	for k != nil && !isVersion(k, v) {
		k, v = l.cursor.Prev()
	}
	return k, v
}

// Positions the cursor on the last key that sorts before every key with the prefix.
func (l *latest) before(prefix []byte) (k, v []byte) {
	if k, _ = l.cursor.Seek(prefix); k == nil {
		return l.cursor.Last()
	}
	return l.cursor.Prev()
}

// Positions the cursor on the last key that has the object ID prefix or sorts before it.
func (l *latest) after(oid []byte) (k, v []byte) {
	return seekLastOf(l.cursor, oid)
}

// Returns true if the object version is yielded by the iterator's options.
func (l *latest) include(v []byte) bool {
	obj := object.Object(v)
	if !obj.Tombstone() {
		return true
	}

	if obj.Destroyed() {
		return l.opts.IncludeDestroyed
	}
	return l.opts.IncludeTombstones || l.opts.IncludeDestroyed
}

func (l *latest) set(k, v []byte) bool {
	l.key, l.value = k, v
	return true
}

func (l *latest) clear() bool {
	l.key, l.value = nil, nil
	return false
}

// Positions the cursor on the last key that has the object ID prefix or sorts before
// it, which is the latest version of the object if the object has any versions.
func seekLastOf(cursor *bbolt.Cursor, oid []byte) (k, v []byte) {
	limit := keys.New(ulid.ULID(oid), nil).ObjectLimit()
	if limit == nil {
		// The object ID is all 0xff bytes, so its versions are the last keys.
		return cursor.Last()
	}

	if k, _ = cursor.Seek(limit); k == nil {
		return cursor.Last()
	}
	return cursor.Prev()
}

// Returns true if the key and value are a stored object version: nested buckets have a
// nil value and other keys are not version keys.
func isVersion(k, v []byte) bool {
	return v != nil && keys.Key(k).Check() == nil
}

// Returns the smallest prefix that sorts after every version of the object of the
// version key, or nil if the object ID is all 0xff bytes.
func objectLimit(key []byte) []byte {
	return keys.Key(key).ObjectLimit()
}
