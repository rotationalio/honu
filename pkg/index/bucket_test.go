package index_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	berrors "go.etcd.io/bbolt/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/ulid"
)

// Checks that only UNIQUE and INDEX buckets can be opened.
func TestOpenBucket(t *testing.T) {
	tests := []struct {
		indexType metadata.IndexType
		err       error
	}{
		{metadata.UNIQUE, nil},
		{metadata.INDEX, nil},
		{metadata.IndexTypeUnknown, index.ErrUnsupportedIndexType},
		{metadata.FOREIGN_KEY, index.ErrUnsupportedIndexType},
		{metadata.VECTOR, index.ErrUnsupportedIndexType},
		{metadata.SEARCH, index.ErrUnsupportedIndexType},
		{metadata.BLOOM, index.ErrUnsupportedIndexType},
		{metadata.IndexType(42), index.ErrUnsupportedIndexType},
	}

	db := openDB(t)
	for _, tc := range tests {
		t.Run(tc.indexType.String(), func(t *testing.T) {
			err := db.Update(func(tx *bbolt.Tx) error {
				bkt, err := tx.CreateBucketIfNotExists([]byte("index"))
				require.NoError(t, err, "the test bucket must be created")

				_, err = index.OpenBucket(bkt, tc.indexType)
				return err
			})
			require.ErrorIs(t, err, tc.err, "only UNIQUE and INDEX are supported in v1")
		})
	}
}

// Checks that a UNIQUE index holds one object per key, rejects a second object with
// the same key without changing the index, and only deletes an object's own entry.
func TestBucketUnique(t *testing.T) {
	db := openDB(t)
	a, b := oid(1), oid(2)
	turtle := mustKey(t, metadata.StringField, "turtle")
	tortoise := mustKey(t, metadata.StringField, "tortoise")

	update(t, db, metadata.UNIQUE, func(idx *index.Bucket) {
		require.False(t, idx.Conflicts(turtle, a), "an empty index has no conflicts")
		require.NoError(t, idx.Put(turtle, a), "the first object with a key is added")
		require.NoError(t, idx.Put(turtle, a), "putting an existing entry again is allowed")
		require.False(t, idx.Conflicts(turtle, a), "an object does not conflict with itself")

		require.True(t, idx.Conflicts(turtle, b), "a second object with the key conflicts")
		require.ErrorIs(t, idx.Put(turtle, b), index.ErrUniqueViolation, "a second object with the key is rejected")
		require.Equal(t, []ulid.ULID{a}, exact(t, idx, turtle), "a rejected put must not change the index")

		require.NoError(t, idx.Put(tortoise, b), "another object can have a different key")
		require.Equal(t, []ulid.ULID{b}, exact(t, idx, tortoise), "each key maps to its own object")

		require.NoError(t, idx.Delete(turtle, b), "deleting another object's key is not an error")
		require.Equal(t, []ulid.ULID{a}, exact(t, idx, turtle), "deleting must keep the entry of a different object")

		require.NoError(t, idx.Delete(turtle, a), "an object's own entry is deleted")
		require.Empty(t, exact(t, idx, turtle), "a deleted key has no objects")
		require.NoError(t, idx.Delete(turtle, a), "deleting a missing entry is not an error")

		require.False(t, idx.Conflicts(turtle, b), "a deleted key no longer conflicts")
		require.NoError(t, idx.Put(turtle, b), "a deleted key can be taken by another object")
	})
}

// Checks that an INDEX maps a key to every object that has it, in object ID order,
// and that a key's lookup does not include keys that it is a prefix of.
func TestBucketIndex(t *testing.T) {
	db := openDB(t)
	us := mustKey(t, metadata.StringField, "US")
	usa := mustKey(t, metadata.StringField, "USA")
	mx := mustKey(t, metadata.StringField, "MX")

	update(t, db, metadata.INDEX, func(idx *index.Bucket) {
		for _, n := range []byte{3, 1, 2} {
			require.False(t, idx.Conflicts(us, oid(n)), "an INDEX never conflicts")
			require.NoError(t, idx.Put(us, oid(n)), "many objects can share a key")
		}
		require.NoError(t, idx.Put(us, oid(1)), "putting an existing entry again is allowed")
		require.NoError(t, idx.Put(usa, oid(4)), "a key that extends another is a different key")
		require.NoError(t, idx.Put(mx, oid(5)), "objects with other keys are added")

		require.Equal(t, []ulid.ULID{oid(1), oid(2), oid(3)}, exact(t, idx, us), "every object with the key, in object ID order, without the longer key")
		require.Equal(t, []ulid.ULID{oid(4)}, exact(t, idx, usa), "the longer key has its own objects")
		require.Empty(t, exact(t, idx, mustKey(t, metadata.StringField, "CA")), "a missing key has no objects")

		require.NoError(t, idx.Delete(us, oid(2)), "one object's entry is deleted")
		require.NoError(t, idx.Delete(us, oid(9)), "deleting a missing entry is not an error")
		require.Equal(t, []ulid.ULID{oid(1), oid(3)}, exact(t, idx, us), "the other objects with the key remain")
	})
}

// Checks that range scans over ints and times return objects in value order, with an
// inclusive start, an exclusive end, and nil for an open bound, for both index types.
func TestBucketRange(t *testing.T) {
	ints := []int64{-1 << 40, -256, -1, 0, 1, 255, 1 << 40}
	base := time.Date(2026, time.December, 13, 0, 0, 0, 0, time.UTC)
	times := []time.Time{base.AddDate(-100, 0, 0), base.Add(-time.Nanosecond), base, base.Add(time.Nanosecond), base.AddDate(1, 0, 0)}

	// Values are put out of order: object n has the value at position n-1.
	for _, indexType := range []metadata.IndexType{metadata.UNIQUE, metadata.INDEX} {
		t.Run(indexType.String()+"/int", func(t *testing.T) {
			update(t, openDB(t), indexType, func(idx *index.Bucket) {
				for _, i := range []int{4, 0, 6, 2, 5, 1, 3} {
					require.NoError(t, idx.Put(mustKey(t, metadata.IntField, ints[i]), oid(byte(i+1))), "the value is added")
				}

				key := func(v int64) []byte { return mustKey(t, metadata.IntField, v) }
				require.Equal(t, oids(1, 2, 3, 4, 5, 6, 7), scan(t, idx, nil, nil), "an open range returns every object in value order")
				require.Equal(t, oids(2, 3, 4, 5), scan(t, idx, key(-256), key(255)), "start is inclusive and end is exclusive")
				require.Equal(t, oids(3, 4, 5), scan(t, idx, key(-100), key(100)), "bounds between values")
				require.Equal(t, oids(1, 2, 3), scan(t, idx, nil, key(0)), "a nil start begins at the first value")
				require.Equal(t, oids(6, 7), scan(t, idx, key(2), nil), "a nil end continues to the last value")
				require.Empty(t, scan(t, idx, key(2), key(255)), "a range with no values is empty")
				require.Empty(t, scan(t, idx, key(255), key(-1)), "a range whose end is before its start is empty")
			})
		})

		t.Run(indexType.String()+"/time", func(t *testing.T) {
			update(t, openDB(t), indexType, func(idx *index.Bucket) {
				for _, i := range []int{2, 4, 0, 3, 1} {
					require.NoError(t, idx.Put(mustKey(t, metadata.TimeField, times[i]), oid(byte(i+1))), "the value is added")
				}

				key := func(v time.Time) []byte { return mustKey(t, metadata.TimeField, v) }
				require.Equal(t, oids(1, 2, 3, 4, 5), scan(t, idx, nil, nil), "an open range returns every object in time order")
				require.Equal(t, oids(2, 3), scan(t, idx, key(times[1]), key(times[3])), "start is inclusive and end is exclusive")
				require.Equal(t, oids(1, 2), scan(t, idx, nil, key(base)), "times before the end")
			})
		})
	}

	t.Run("INDEX/shared values", func(t *testing.T) {
		update(t, openDB(t), metadata.INDEX, func(idx *index.Bucket) {
			key := func(v int64) []byte { return mustKey(t, metadata.IntField, v) }
			require.NoError(t, idx.Put(key(2), oid(1)), "the value is added")
			require.NoError(t, idx.Put(key(1), oid(3)), "the value is added")
			require.NoError(t, idx.Put(key(1), oid(2)), "the value is added")
			require.NoError(t, idx.Put(key(3), oid(4)), "the value is added")

			require.Equal(t, oids(2, 3, 1), scan(t, idx, key(1), key(3)), "objects sharing a value are ordered by ID within the value")
		})
	})
}

// Checks that prefix lookups on strings return the objects whose values start with the
// prefix, in value order, and that a NUL in the prefix is matched exactly.
func TestBucketPrefix(t *testing.T) {
	values := []string{"car", "cart", "cat", "ca\x00t", "dog", "c"}

	for _, indexType := range []metadata.IndexType{metadata.UNIQUE, metadata.INDEX} {
		t.Run(indexType.String(), func(t *testing.T) {
			update(t, openDB(t), indexType, func(idx *index.Bucket) {
				for i, v := range values {
					require.NoError(t, idx.Put(mustKey(t, metadata.StringField, v), oid(byte(i+1))), "the value is added")
				}

				prefix := func(p string) []ulid.ULID {
					key, err := index.EncodePrefix(metadata.StringField, p)
					require.NoError(t, err, "the prefix must encode")

					found, err := idx.Prefix(key)
					require.NoError(t, err, "the prefix lookup must succeed")
					return found
				}

				require.Equal(t, oids(6, 4, 1, 2, 3), prefix("c"), "every value starting with c, in value order")
				require.Equal(t, oids(4, 1, 2, 3), prefix("ca"), "the value c is shorter than the prefix")
				require.Equal(t, oids(1, 2), prefix("car"), "the prefix matches the whole value and longer values")
				require.Equal(t, oids(4), prefix("ca\x00"), "a NUL in the prefix matches only values with a NUL")
				require.Equal(t, oids(6, 4, 1, 2, 3, 5), prefix(""), "an empty prefix matches every value, in value order")
				require.Empty(t, prefix("z"), "no values start with z")
			})
		})
	}
}

// Checks that an entry that does not hold an object ID is reported rather than
// returned, and that nested buckets are skipped by lookups.
func TestBucketCorrupt(t *testing.T) {
	key := mustKey(t, metadata.StringField, "turtle")

	for _, indexType := range []metadata.IndexType{metadata.UNIQUE, metadata.INDEX} {
		t.Run(indexType.String(), func(t *testing.T) {
			err := openDB(t).Update(func(tx *bbolt.Tx) error {
				bkt, err := tx.CreateBucket([]byte("index"))
				require.NoError(t, err, "the test bucket must be created")

				_, err = bkt.CreateBucket(mustKey(t, metadata.StringField, "nested"))
				require.NoError(t, err, "a nested bucket must be created")

				idx, err := index.OpenBucket(bkt, indexType)
				require.NoError(t, err, "the index must open")
				require.Empty(t, scan(t, idx, nil, nil), "a nested bucket is not an entry")

				require.NoError(t, bkt.Put(key, []byte{0x01, 0x02}), "the corrupt entry must be written")
				_, err = idx.Range(nil, nil)
				require.ErrorIs(t, err, index.ErrCorruptEntry, "a range over a corrupt entry must fail")
				_, err = idx.Prefix(key)
				require.ErrorIs(t, err, index.ErrCorruptEntry, "a prefix lookup of a corrupt entry must fail")
				_, err = idx.Exact(key)
				require.ErrorIs(t, err, index.ErrCorruptEntry, "an exact lookup of a corrupt entry must fail")
				return nil
			})
			require.NoError(t, err, "the transaction must succeed")
		})
	}
}

// Checks that writes in a read-only transaction fail and lookups succeed.
func TestBucketReadOnly(t *testing.T) {
	db := openDB(t)
	key := mustKey(t, metadata.StringField, "turtle")
	update(t, db, metadata.INDEX, func(idx *index.Bucket) {
		require.NoError(t, idx.Put(key, oid(1)), "the entry is added")
	})

	err := db.View(func(tx *bbolt.Tx) error {
		idx, err := index.OpenBucket(tx.Bucket([]byte("index")), metadata.INDEX)
		require.NoError(t, err, "the index must open")

		require.Equal(t, oids(1), exact(t, idx, key), "lookups work in a read-only transaction")
		require.ErrorIs(t, idx.Put(key, oid(2)), berrors.ErrTxNotWritable, "a put needs a writable transaction")
		require.ErrorIs(t, idx.Delete(key, oid(1)), berrors.ErrTxNotWritable, "a delete needs a writable transaction")
		return nil
	})
	require.NoError(t, err, "the transaction must succeed")
}

func openDB(t *testing.T) *bbolt.DB {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(t.TempDir(), "index.db"), 0600, nil)
	require.NoError(t, err, "the test database must open")
	t.Cleanup(func() { db.Close() })
	return db
}

// Runs fn with an index of the type in a writable transaction that is committed.
func update(t *testing.T, db *bbolt.DB, indexType metadata.IndexType, fn func(*index.Bucket)) {
	t.Helper()
	err := db.Update(func(tx *bbolt.Tx) error {
		bkt, err := tx.CreateBucketIfNotExists([]byte("index"))
		require.NoError(t, err, "the test bucket must be created")

		idx, err := index.OpenBucket(bkt, indexType)
		require.NoError(t, err, "the index must open")

		fn(idx)
		return nil
	})
	require.NoError(t, err, "the transaction must commit")
}

func exact(t *testing.T, idx *index.Bucket, key []byte) []ulid.ULID {
	t.Helper()
	found, err := idx.Exact(key)
	require.NoError(t, err, "the exact lookup must succeed")
	return found
}

func scan(t *testing.T, idx *index.Bucket, start, end []byte) []ulid.ULID {
	t.Helper()
	found, err := idx.Range(start, end)
	require.NoError(t, err, "the range lookup must succeed")
	return found
}

// Returns an object ID that sorts by n.
func oid(n byte) ulid.ULID {
	var id ulid.ULID
	id[len(id)-1] = n
	return id
}

func oids(ns ...byte) []ulid.ULID {
	out := make([]ulid.ULID, 0, len(ns))
	for _, n := range ns {
		out = append(out, oid(n))
	}
	return out
}
