package store

import (
	"bytes"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/iterator"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/honu/pkg/store/options"
	"go.rtnl.ai/ulid"
)

// Query returns an iterator over the latest version of each live object that the match
// selects in the index, in index order: by value, then by object ID for objects that
// share a value. The index is identified by its ID (a ulid.ULID) or its name, and a nil
// match yields every object in the index (see options.Match).
//
// The index and the objects are read in the transaction of the collection, so a query
// never yields a deleted object or an entry that has no object. Every matching object
// ID is read into memory when Query is called (see Lookup for why), and the objects are
// read from the collection bucket as the iterator moves.
//
// If the query cannot run, the iterator is empty and its Error is ErrNoIndex for an
// unknown index, the ValidationErrors of the match if it sets more than one kind of
// match (see options.Match.Validate), or an IndexError wrapping ErrIndexLookup if a value cannot be used with the index. The
// iterator must be released before the transaction ends.
func (c *Collection) Query(identifier any, match *options.Match) iterator.Iterator {
	var (
		idx *metadata.Index
		err error
	)

	if idx, err = c.Index(identifier); err != nil {
		return iterator.Empty(err)
	}

	if match == nil {
		match = &options.Match{}
	}

	if err = match.Validate(); err != nil {
		return iterator.Empty(err)
	}

	var ids []ulid.ULID
	switch {
	case match.Value != nil:
		ids, err = c.Lookup(idx.Name, match.Value)
	case match.Prefix != nil:
		ids, err = c.LookupPrefix(idx.Name, match.Prefix)
	default:
		ids, err = c.LookupRange(idx.Name, match.Start, match.End)
	}

	if err != nil {
		return iterator.Empty(err)
	}
	return &queryIterator{bkt: c.bkt, ids: ids}
}

// Index returns the index of the collection with the ID (a ulid.ULID) or name.
// ErrNoIndex is returned if the collection has no such index or the identifier is
// neither an ID nor a name.
func (c *Collection) Index(identifier any) (*metadata.Index, error) {
	return findIndex(c.Indexes, identifier)
}

// Returns the index with the ID (a ulid.ULID) or the name (a string), or ErrNoIndex.
// Index names are stored in their canonical form, so a name matches without regard to
// case.
func findIndex(indexes []*metadata.Index, identifier any) (*metadata.Index, error) {
	if name, ok := identifier.(string); ok {
		identifier = metadata.CanonicalName(name)
	}

	for _, idx := range indexes {
		switch v := identifier.(type) {
		case ulid.ULID:
			if idx.ID == v {
				return idx, nil
			}
		case string:
			if idx.Name == v {
				return idx, nil
			}
		}
	}
	return nil, errors.ErrNoIndex
}

// queryIterator yields the latest version of each object in a list of object IDs, in
// the order of the list, skipping IDs whose latest version is a tombstone or that have
// no stored version. The position is the index in ids of the current object; the key
// and value are its latest version, or nil if the iterator is not positioned on an
// object.
type queryIterator struct {
	bkt     *bbolt.Bucket
	ids     []ulid.ULID
	started bool
	pos     int
	key     []byte
	value   []byte
}

var _ iterator.Iterator = (*queryIterator)(nil)

func (q *queryIterator) Key() keys.Key {
	if len(q.key) != 0 {
		return keys.Key(bytes.Clone(q.key))
	}
	return nil
}

func (q *queryIterator) Object() object.Object {
	if len(q.value) != 0 {
		return object.Object(bytes.Clone(q.value))
	}
	return nil
}

// Error always returns nil: the errors of a query are returned by an empty iterator
// when the query is made, and skipping IDs that are not live objects is not an error.
func (q *queryIterator) Error() error {
	return nil
}

// Seek moves the iterator to the object whose ID is the first 16 bytes of the key, if
// the query yields it. Results are in index order rather than key order, so Seek finds
// one object rather than the first key after the given key; it returns false and
// leaves the iterator exhausted if the query does not yield the object.
func (q *queryIterator) Seek(key []byte) bool {
	if q.released() {
		return false
	}

	q.started = true
	if len(key) >= len(ulid.ULID{}) {
		oid := ulid.ULID(key[:len(ulid.ULID{})])
		for i, id := range q.ids {
			if id == oid && q.load(i) {
				return true
			}
		}
	}

	return q.clear()
}

// Next moves the iterator to the next object, or to the first object if Next is the
// first call. Once exhausted, the iterator stays exhausted.
func (q *queryIterator) Next() bool {
	if q.released() {
		return false
	}

	if !q.started {
		q.started = true
		return q.forward(0)
	}

	if q.key == nil {
		return false
	}
	return q.forward(q.pos + 1)
}

// Prev moves the iterator to the previous object, or to the last object if Prev is the
// first call. Once exhausted, the iterator stays exhausted.
func (q *queryIterator) Prev() bool {
	if q.released() {
		return false
	}

	if !q.started {
		q.started = true
		return q.backward(len(q.ids) - 1)
	}

	if q.key == nil {
		return false
	}
	return q.backward(q.pos - 1)
}

// First moves the iterator to the first object.
func (q *queryIterator) First() bool {
	if q.released() {
		return false
	}

	q.started = true
	return q.forward(0)
}

// Last moves the iterator to the last object.
func (q *queryIterator) Last() bool {
	if q.released() {
		return false
	}

	q.started = true
	return q.backward(len(q.ids) - 1)
}

func (q *queryIterator) Release() {
	q.bkt = nil
	q.ids = nil
	q.key, q.value = nil, nil
}

func (q *queryIterator) released() bool {
	return q.bkt == nil
}

// Positions the iterator on the first object at or after position i that is yielded.
func (q *queryIterator) forward(i int) bool {
	for ; i < len(q.ids); i++ {
		if q.load(i) {
			return true
		}
	}
	return q.clear()
}

// Positions the iterator on the last object at or before position i that is yielded.
func (q *queryIterator) backward(i int) bool {
	for ; i >= 0; i-- {
		if q.load(i) {
			return true
		}
	}
	return q.clear()
}

// Positions the iterator on the latest version of the object at position i, and
// returns false if that version is a tombstone or the object has no stored version.
func (q *queryIterator) load(i int) bool {
	key, value := latestVersion(q.bkt, q.ids[i])
	if key == nil || object.Object(value).Tombstone() {
		return false
	}

	q.pos = i
	q.key, q.value = key, value
	return true
}

// Leaves the iterator exhausted: not positioned on an object.
func (q *queryIterator) clear() bool {
	q.key, q.value = nil, nil
	return false
}
