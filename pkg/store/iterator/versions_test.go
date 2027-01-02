package iterator_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/store/iterator"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

func TestVersions(t *testing.T) {
	db := setupLatestDatabase(t)

	tx, err := db.Begin(false)
	require.NoError(t, err, "could not begin a read-only transaction")
	t.Cleanup(func() { tx.Rollback() })

	bkt := tx.Bucket(testBucket)
	require.NotNil(t, bkt, "expected the test bucket to exist")

	// Collects the version IDs yielded by calling step until it returns false, and
	// checks that each yielded version belongs to the object and matches its key.
	collect := func(t *testing.T, iter iterator.Iterator, oid ulid.ULID, step func() bool) (vids []uint64) {
		t.Helper()
		vids = []uint64{} // not nil, so that an empty result equals an empty expected slice
		for step() {
			key := iter.Key()
			require.Equal(t, oid, key.ObjectID(), "expected only versions of the object")

			meta, err := iter.Object().Metadata()
			require.NoError(t, err, "could not decode the metadata of a version")
			require.Equal(t, key.Version(), meta.Version.Scalar, "expected the version to be stored under its key")
			vids = append(vids, key.Version().VID)
		}
		require.NoError(t, iter.Error(), "expected no iterator error")
		require.Nil(t, iter.Key(), "expected no key once the iterator is exhausted")
		require.Nil(t, iter.Object(), "expected no object once the iterator is exhausted")
		return vids
	}

	// Returns the version IDs of the fixture object from newest to oldest.
	newestFirst := func(f latestFixture) (vids []uint64) {
		for i := range slices.Backward(f.versions) {
			vids = append(vids, f.first+uint64(i))
		}
		return vids
	}

	// Every fixture object, including tombstones, destroy markers, an object with a
	// nested bucket keyed by its ID, and objects whose neighbors need a carry.
	for _, f := range latestFixtures {
		expected := newestFirst(f)

		t.Run(f.name, func(t *testing.T) {
			t.Run("Next", func(t *testing.T) {
				iter := iterator.Versions(bkt.Cursor(), f.oid)
				defer iter.Release()
				require.Equal(t, expected, collect(t, iter, f.oid, iter.Next), "expected every version from newest to oldest")
				require.False(t, iter.Next(), "expected an exhausted iterator to stay exhausted")
			})

			t.Run("Prev", func(t *testing.T) {
				iter := iterator.Versions(bkt.Cursor(), f.oid)
				defer iter.Release()
				require.Equal(t, reversedVIDs(expected), collect(t, iter, f.oid, iter.Prev), "expected every version from oldest to newest")
				require.False(t, iter.Prev(), "expected an exhausted iterator to stay exhausted")
			})

			t.Run("FirstLast", func(t *testing.T) {
				iter := iterator.Versions(bkt.Cursor(), f.oid)
				defer iter.Release()

				require.True(t, iter.Last(), "expected Last to find the oldest version")
				require.Equal(t, f.first, iter.Key().Version().VID, "expected Last to move to the oldest version")

				require.True(t, iter.First(), "expected First to find the newest version")
				require.Equal(t, expected[0], iter.Key().Version().VID, "expected First to move to the newest version")
				require.Equal(t, expected[1:], collect(t, iter, f.oid, iter.Next), "expected Next to move to older versions from the newest")
			})
		})
	}

	t.Run("Reverse", func(t *testing.T) {
		f := latestFixtures[0]
		iter := iterator.Versions(bkt.Cursor(), f.oid)
		defer iter.Release()

		require.True(t, iter.Next(), "expected the newest version")
		require.True(t, iter.Next(), "expected the next older version")
		require.Equal(t, uint64(2), iter.Key().Version().VID, "expected Next to move to an older version")

		require.True(t, iter.Prev(), "expected Prev to find a newer version")
		require.Equal(t, uint64(3), iter.Key().Version().VID, "expected Prev to move to a newer version")
		require.False(t, iter.Prev(), "expected no version newer than the newest")
	})

	t.Run("NoVersions", func(t *testing.T) {
		for _, oid := range []ulid.ULID{bucketOnlyOID, beforeAllOID, fixtureOID(0x10, 0x11)} {
			for _, step := range []func(iterator.Iterator) bool{
				iterator.Iterator.Next, iterator.Iterator.Prev, iterator.Iterator.First, iterator.Iterator.Last,
			} {
				iter := iterator.Versions(bkt.Cursor(), oid)
				require.False(t, step(iter), "expected no versions for object %s", oid)
				require.NoError(t, iter.Error(), "expected an empty iterator not to be an error")
				iter.Release()
			}
		}
	})

	t.Run("Seek", func(t *testing.T) {
		f := latestFixtures[0] // versions 1 to 3 with PID 1 and a nested bucket keyed by its ID
		version := func(pid uint32, vid uint64) []byte {
			return keys.New(f.oid, &lamport.Scalar{PID: pid, VID: vid})
		}

		tests := []struct {
			name     string
			key      []byte
			expected []uint64 // the version found by Seek and the older versions after it
		}{
			{name: "Version", key: version(1, 2), expected: []uint64{2, 1}},
			{name: "Newest", key: version(1, 3), expected: []uint64{3, 2, 1}},
			{name: "BetweenVersions", key: version(2, 2), expected: []uint64{2, 1}},
			{name: "AfterNewest", key: version(1, 9), expected: []uint64{3, 2, 1}},
			{name: "LaterObject", key: latestFixtures[5].oid[:], expected: []uint64{3, 2, 1}},
			{name: "BeforeOldest", key: f.oid[:], expected: nil},
			{name: "EarlierObject", key: beforeAllOID[:], expected: nil},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				iter := iterator.Versions(bkt.Cursor(), f.oid)
				defer iter.Release()

				if tc.expected == nil {
					require.False(t, iter.Seek(tc.key), "expected Seek before the oldest version to find nothing")
					require.Nil(t, iter.Key(), "expected no key when Seek finds nothing")
					return
				}

				require.True(t, iter.Seek(tc.key), "expected Seek to find a version")
				vids := append([]uint64{iter.Key().Version().VID}, collect(t, iter, f.oid, iter.Next)...)
				require.Equal(t, tc.expected, vids, "expected Seek to move to the version at or older than the key")
			})
		}

		// The all 0xff object ID has no limit, so a key after it is the end of the bucket.
		t.Run("MaxObject", func(t *testing.T) {
			iter := iterator.Versions(bkt.Cursor(), maxOID)
			defer iter.Release()
			require.True(t, iter.Seek(append(maxOID[:], 0xff, 0xff)), "expected Seek past the end of the bucket to find the newest version")
			require.Equal(t, uint64(2), iter.Key().Version().VID, "expected the newest version of the max object")
		})
	})

	t.Run("Release", func(t *testing.T) {
		iter := iterator.Versions(bkt.Cursor(), latestFixtures[0].oid)
		require.True(t, iter.Next(), "expected Next to find a version before Release")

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
}

// Returns the version IDs in reverse order.
func reversedVIDs(vids []uint64) []uint64 {
	out := make([]uint64, 0, len(vids))
	for _, vid := range slices.Backward(vids) {
		out = append(out, vid)
	}
	return out
}
