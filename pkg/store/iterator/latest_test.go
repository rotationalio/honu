package iterator_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/iterator"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/honu/pkg/store/options"
	"go.rtnl.ai/ulid"
)

// The kinds of object version written to the latest iterator fixture.
type versionKind uint8

const (
	live versionKind = iota
	tombstone
	destroyMarker
)

// An object in the latest iterator fixture and the kind of each of its versions; the
// first version has version ID first and the versions follow in order.
type latestFixture struct {
	name     string
	oid      ulid.ULID
	first    uint64
	versions []versionKind
}

// Returns the version ID and kind of the latest version of the fixture object.
func (f latestFixture) latest() (uint64, versionKind) {
	n := len(f.versions)
	return f.first + uint64(n) - 1, f.versions[n-1]
}

// Returns an object ID that is the same for every object except its last two bytes.
func fixtureOID(a, b byte) ulid.ULID {
	return ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, a, b}
}

var (
	maxOID = ulid.ULID{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

	// Object IDs with no versions: a nested bucket, and an ID before every object.
	bucketOnlyOID = fixtureOID(0x10, 0x50)
	beforeAllOID  = fixtureOID(0x00, 0x00)

	// The fixture objects in object ID order.
	latestFixtures = []latestFixture{
		{name: "updated", oid: fixtureOID(0x10, 0x00), first: 1, versions: []versionKind{live, live, live}},
		{name: "deleted", oid: fixtureOID(0x10, 0x10), first: 1, versions: []versionKind{live, tombstone}},
		{name: "destroyed", oid: fixtureOID(0x10, 0x20), first: 3, versions: []versionKind{destroyMarker}},
		{name: "recreated", oid: fixtureOID(0x10, 0x30), first: 1, versions: []versionKind{live, tombstone, live}},
		{name: "destroyedThenCreated", oid: fixtureOID(0x10, 0x40), first: 3, versions: []versionKind{destroyMarker, live}},
		{name: "tail", oid: fixtureOID(0x20, 0xff), first: 1, versions: []versionKind{live}},
		{name: "afterTail", oid: fixtureOID(0x21, 0x00), first: 1, versions: []versionKind{live, tombstone}},
		{name: "max", oid: maxOID, first: 1, versions: []versionKind{live, live}},
	}
)

// Returns the names of the fixture objects that the options yield, in object ID order.
func expectedLatest(opts options.ListOptions) (names []string) {
	for _, f := range latestFixtures {
		_, kind := f.latest()
		switch {
		case kind == live,
			kind == tombstone && (opts.IncludeTombstones || opts.IncludeDestroyed),
			kind == destroyMarker && opts.IncludeDestroyed:
			names = append(names, f.name)
		}
	}
	return names
}

// Returns the names in reverse order.
func reversed(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range slices.Backward(names) {
		out = append(out, name)
	}
	return out
}

// Returns the names from the first name onward, or up to and including the last name.
func from(names []string, first string) []string {
	for i, name := range names {
		if name == first {
			return names[i:]
		}
	}
	return nil
}

func through(names []string, last string) []string {
	for i, name := range names {
		if name == last {
			return names[:i+1]
		}
	}
	return nil
}

func TestLatest(t *testing.T) {
	db := setupLatestDatabase(t)

	tx, err := db.Begin(false)
	require.NoError(t, err, "could not begin a read-only transaction")
	t.Cleanup(func() { tx.Rollback() })

	bkt := tx.Bucket(testBucket)
	require.NotNil(t, bkt, "expected the test bucket to exist")

	// Returns a new iterator over the fixture bucket.
	newLatest := func(opts options.ListOptions) iterator.Iterator {
		return iterator.Latest(bkt.Cursor(), &opts)
	}

	// Returns the name of the fixture object that the iterator is positioned on, and
	// checks that the iterator yields its latest version.
	current := func(t *testing.T, iter iterator.Iterator) string {
		t.Helper()
		key := iter.Key()
		require.NotNil(t, key, "expected the iterator to be positioned on an object")

		obj := iter.Object()
		meta, err := obj.Metadata()
		require.NoError(t, err, "could not decode the metadata of the yielded object")
		require.Equal(t, key.Version(), meta.Version.Scalar, "expected the object to be stored under its key")

		for _, f := range latestFixtures {
			if f.oid == key.ObjectID() {
				vid, kind := f.latest()
				require.Equal(t, vid, key.Version().VID, "expected the latest version of %s", f.name)
				require.Equal(t, kind != live, obj.Tombstone(), "expected the tombstone flag of the latest version of %s", f.name)
				require.Equal(t, kind == destroyMarker, obj.Destroyed(), "expected the destroyed flag of the latest version of %s", f.name)
				return f.name
			}
		}

		require.Fail(t, "unexpected object", "the iterator yielded object %s that is not in the fixture", key.ObjectID())
		return ""
	}

	// Collects the names of the objects yielded by calling step until it returns false.
	collect := func(t *testing.T, iter iterator.Iterator, step func() bool) (names []string) {
		t.Helper()
		for step() {
			names = append(names, current(t, iter))
		}
		require.NoError(t, iter.Error(), "expected no iterator error")
		require.Nil(t, iter.Key(), "expected no key once the iterator is exhausted")
		require.Nil(t, iter.Object(), "expected no object once the iterator is exhausted")
		return names
	}

	cases := []struct {
		name string
		opts options.ListOptions
	}{
		{name: "LiveOnly", opts: options.ListOptions{}},
		{name: "IncludeTombstones", opts: options.ListOptions{IncludeTombstones: true}},
		{name: "IncludeDestroyed", opts: options.ListOptions{IncludeDestroyed: true}},
		{name: "IncludeBoth", opts: options.ListOptions{IncludeTombstones: true, IncludeDestroyed: true}},
	}

	for _, o := range cases {
		expected := expectedLatest(o.opts)

		t.Run(o.name, func(t *testing.T) {
			t.Run("Next", func(t *testing.T) {
				iter := newLatest(o.opts)
				defer iter.Release()
				require.Equal(t, expected, collect(t, iter, iter.Next), "expected the latest version of each object in object ID order")
				require.False(t, iter.Next(), "expected an exhausted iterator to stay exhausted")
			})

			t.Run("Prev", func(t *testing.T) {
				iter := newLatest(o.opts)
				defer iter.Release()
				require.Equal(t, reversed(expected), collect(t, iter, iter.Prev), "expected the latest version of each object in reverse object ID order")
				require.False(t, iter.Prev(), "expected an exhausted iterator to stay exhausted")
			})

			t.Run("FirstLast", func(t *testing.T) {
				iter := newLatest(o.opts)
				defer iter.Release()

				require.True(t, iter.Last(), "expected Last to find an object")
				require.Equal(t, expected[len(expected)-1], current(t, iter), "expected Last to move to the last object")
				require.Equal(t, reversed(expected[:len(expected)-1]), collect(t, iter, iter.Prev), "expected Prev to move backward from the last object")

				require.True(t, iter.First(), "expected First to find an object")
				require.Equal(t, expected[0], current(t, iter), "expected First to move to the first object")
				require.Equal(t, expected[1:], collect(t, iter, iter.Next), "expected Next to move forward from the first object")
			})

			// Changing direction returns to the neighboring objects.
			t.Run("Reverse", func(t *testing.T) {
				iter := newLatest(o.opts)
				defer iter.Release()

				for i := range 3 {
					require.True(t, iter.Next(), "expected Next to find object %d", i)
				}
				require.Equal(t, expected[2], current(t, iter), "expected the third object")

				require.True(t, iter.Prev(), "expected Prev to find the previous object")
				require.Equal(t, expected[1], current(t, iter), "expected Prev to move back one object")

				require.True(t, iter.Next(), "expected Next to find the next object")
				require.Equal(t, expected[2], current(t, iter), "expected Next to move forward one object")
			})
		})
	}

	t.Run("Start", func(t *testing.T) {
		all := options.ListOptions{IncludeDestroyed: true}
		tests := []struct {
			name  string
			opts  options.ListOptions
			start ulid.ULID
			next  []string
			prev  []string
		}{
			{name: "Live", start: latestFixtures[3].oid, next: from(expectedLatest(options.ListOptions{}), "recreated"), prev: reversed(through(expectedLatest(options.ListOptions{}), "recreated"))},
			{name: "SkippedObject", start: latestFixtures[1].oid, next: from(expectedLatest(options.ListOptions{}), "recreated"), prev: []string{"updated"}},
			{name: "IncludedTombstone", opts: all, start: latestFixtures[1].oid, next: from(expectedLatest(all), "deleted"), prev: []string{"deleted", "updated"}},
			{name: "BucketOnly", start: bucketOnlyOID, next: []string{"tail", "max"}, prev: reversed(through(expectedLatest(options.ListOptions{}), "destroyedThenCreated"))},
			{name: "BeforeAll", start: beforeAllOID, next: expectedLatest(options.ListOptions{}), prev: nil},
			{name: "Max", start: maxOID, next: []string{"max"}, prev: reversed(expectedLatest(options.ListOptions{}))},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				opts := tc.opts
				opts.Start = tc.start

				iter := newLatest(opts)
				require.Equal(t, tc.next, collect(t, iter, iter.Next), "expected Next to begin at the start ID")
				iter.Release()

				iter = newLatest(opts)
				require.Equal(t, tc.prev, collect(t, iter, iter.Prev), "expected Prev to begin at the start ID")
				iter.Release()
			})
		}
	})

	t.Run("Seek", func(t *testing.T) {
		tests := []struct {
			name     string
			key      []byte
			expected string // empty if nothing is found
		}{
			{name: "Object", key: latestFixtures[0].oid[:], expected: "updated"},
			{name: "SkippedObject", key: latestFixtures[2].oid[:], expected: "recreated"},
			{name: "VersionKey", key: keys.New(latestFixtures[0].oid, &lamport.Scalar{PID: 1, VID: 2}), expected: "updated"},
			{name: "BucketOnly", key: bucketOnlyOID[:], expected: "tail"},
			{name: "Max", key: maxOID[:], expected: "max"},
			{name: "PastEnd", key: append(maxOID[:], 0xff, 0xff), expected: ""},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				iter := newLatest(options.ListOptions{})
				defer iter.Release()

				if tc.expected == "" {
					require.False(t, iter.Seek(tc.key), "expected Seek past the last object to find nothing")
					require.Nil(t, iter.Key(), "expected no key when Seek finds nothing")
					return
				}

				require.True(t, iter.Seek(tc.key), "expected Seek to find an object")
				require.Equal(t, tc.expected, current(t, iter), "expected Seek to move to the first object at or after the key")
			})
		}
	})

	// Nil options list every live object, and the options are copied so that changing
	// them after the iterator is created does not change the iteration.
	t.Run("Options", func(t *testing.T) {
		live := expectedLatest(options.ListOptions{})

		iter := iterator.Latest(bkt.Cursor(), nil)
		require.Equal(t, live, collect(t, iter, iter.Next), "expected nil options to list every live object")
		iter.Release()

		opts := &options.ListOptions{}
		iter = iterator.Latest(bkt.Cursor(), opts)
		opts.IncludeDestroyed = true
		opts.Start = maxOID
		require.Equal(t, live, collect(t, iter, iter.Next), "expected changes to the options after the iterator is created to be ignored")
		iter.Release()
	})

	t.Run("Release", func(t *testing.T) {
		iter := newLatest(options.ListOptions{})
		require.True(t, iter.Next(), "expected Next to find an object before Release")

		iter.Release()
		iter.Release()
		require.Nil(t, iter.Key(), "expected no key after Release")
		require.Nil(t, iter.Object(), "expected no object after Release")
		require.False(t, iter.Next(), "expected Next to return false after Release")
		require.False(t, iter.Prev(), "expected Prev to return false after Release")
		require.False(t, iter.First(), "expected First to return false after Release")
		require.False(t, iter.Last(), "expected Last to return false after Release")
		require.False(t, iter.Seek(latestFixtures[0].oid[:]), "expected Seek to return false after Release")
	})

	t.Run("Empty", func(t *testing.T) {
		empty := tx.Bucket(emptyBucket)
		require.NotNil(t, empty, "expected the empty bucket to exist")

		for _, step := range []func(iterator.Iterator) bool{
			iterator.Iterator.Next, iterator.Iterator.Prev, iterator.Iterator.First, iterator.Iterator.Last,
		} {
			iter := iterator.Latest(empty.Cursor(), &options.ListOptions{IncludeDestroyed: true})
			require.False(t, step(iter), "expected a bucket with only a nested bucket to have no objects")
			iter.Release()
		}
	})
}

// A bucket that holds only a nested bucket and no object versions.
var emptyBucket = []byte("empty-bucket")

// Creates a bbolt database with the latest iterator fixture objects, a nested bucket
// with no versions, a nested bucket keyed by the object ID of a fixture object, and a
// bucket that holds only a nested bucket.
func setupLatestDatabase(t *testing.T) *bbolt.DB {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(t.TempDir(), "latest_test.db"), 0644, nil)
	require.NoError(t, err, "could not open the bbolt database")
	t.Cleanup(func() { db.Close() })

	err = db.Update(func(tx *bbolt.Tx) error {
		bkt, err := tx.CreateBucket(testBucket)
		require.NoError(t, err, "could not create the test bucket")

		for _, f := range latestFixtures {
			for i, kind := range f.versions {
				version := &metadata.Version{
					Scalar:    lamport.Scalar{PID: 1, VID: f.first + uint64(i)},
					Tombstone: kind != live,
					Destroyed: kind == destroyMarker,
					Created:   time.Now(),
				}
				if version.Scalar.VID > 1 {
					version.Parent = &lamport.Scalar{PID: 1, VID: version.Scalar.VID - 1}
				}

				var data []byte
				if kind == live {
					data = []byte(`{"name":"` + f.name + `"}`)
				}

				obj, err := object.Marshal(&metadata.Metadata{ObjectID: f.oid, Version: version}, data)
				require.NoError(t, err, "could not marshal a fixture version")
				require.NoError(t, bkt.Put(keys.New(f.oid, &version.Scalar), obj), "could not store a fixture version")
			}
		}

		// Nested buckets are not objects.
		_, err = bkt.CreateBucket(bucketOnlyOID[:])
		require.NoError(t, err, "could not create a nested bucket with no versions")

		_, err = bkt.CreateBucket(latestFixtures[0].oid[:])
		require.NoError(t, err, "could not create a nested bucket keyed by an object ID")

		empty, err := tx.CreateBucket(emptyBucket)
		require.NoError(t, err, "could not create the empty bucket")

		_, err = empty.CreateBucket([]byte("index"))
		require.NoError(t, err, "could not create a nested bucket in the empty bucket")
		return nil
	})
	require.NoError(t, err, "could not populate the bbolt database")
	return db
}
