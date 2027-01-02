package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/iterator"
	"go.rtnl.ai/honu/pkg/store/options"
	"go.rtnl.ai/ulid"
)

// Checks that exact, prefix, and range queries over string, int, and time fields yield
// the latest version of each matching object in index order, and that a unique index
// yields one object or none.
func TestCollectionQuery(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	base := time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC)
	at := func(days int) string { return base.AddDate(0, 0, days).Format(time.RFC3339) }

	// Objects are created out of value order so that index order differs from ID order.
	create(t, db, turtles, oid(1), `{"tag": "leatherback", "sightings": [{"country": "US"}, {"country": "MX"}], "length": 180, "seen": "`+at(2)+`"}`)
	create(t, db, turtles, oid(2), `{"tag": "loggerhead", "sightings": [{"country": "US"}], "length": 90, "seen": "`+at(0)+`"}`)
	create(t, db, turtles, oid(3), `{"tag": "green", "sightings": [{"country": "CR"}], "length": -1, "seen": "`+at(1)+`"}`)
	create(t, db, turtles, oid(4), `{"tag": "hatchling", "length": 90}`)
	update(t, db, turtles, oid(2), `{"tag": "loggerhead", "sightings": [{"country": "US"}], "length": 95, "seen": "`+at(0)+`"}`)

	tests := []struct {
		name     string
		index    any
		match    *options.Match
		expected []ulid.ULID
	}{
		{"exact string", "country", &options.Match{Value: "US"}, ids(oid(1), oid(2))},
		{"exact string by ID", store.IndexID(turtles, "country"), &options.Match{Value: "MX"}, ids(oid(1))},
		{"exact no match", "country", &options.Match{Value: "CA"}, nil},
		{"exact int", "length", &options.Match{Value: int64(90)}, ids(oid(4))},
		{"exact int of updated object", "length", &options.Match{Value: int64(95)}, ids(oid(2))},
		{"unique", "tag", &options.Match{Value: "green"}, ids(oid(3))},
		{"unique none", "tag", &options.Match{Value: "olive"}, nil},
		{"prefix", "tag", &options.Match{Prefix: "l"}, ids(oid(1), oid(2))},
		{"prefix none", "tag", &options.Match{Prefix: "z"}, nil},
		{"whole index", "length", nil, ids(oid(3), oid(4), oid(2), oid(1))},
		{"whole index empty match", "tag", &options.Match{}, ids(oid(3), oid(4), oid(1), oid(2))},
		{"int range", "length", &options.Match{Start: int64(0), End: int64(180)}, ids(oid(4), oid(2))},
		{"int range open start", "length", &options.Match{End: int64(90)}, ids(oid(3))},
		{"int range open end", "length", &options.Match{Start: int64(95)}, ids(oid(2), oid(1))},
		{"time range", "seen", &options.Match{Start: base, End: base.AddDate(0, 0, 2)}, ids(oid(2), oid(3))},
		{"time order", "seen", nil, ids(oid(2), oid(3), oid(1))},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			found := query(t, db, turtles, tc.index, tc.match)
			require.Equal(t, tc.expected, found, "the query must yield the matching objects in index order")
		})
	}

	t.Run("latest version", func(t *testing.T) {
		readCollection(t, db, turtles, func(col *store.Collection) any {
			iter := col.Query("length", &options.Match{Value: int64(95)})
			defer iter.Release()

			require.True(t, iter.Next(), "the updated object must be yielded")
			meta, err := iter.Object().Metadata()
			require.NoError(t, err, "the yielded object must decode")
			require.Equal(t, latestVersion(t, db, turtles, oid(2)), meta.Version.Scalar, "the query must yield the latest version")

			key := iter.Key()
			require.NotNil(t, key, "the iterator must have the key of the object")
			require.Equal(t, oid(2), key.ObjectID(), "the key must be the key of the yielded object")
			return nil
		})
	})
}

// Checks that a query never yields deleted or destroyed objects.
func TestCollectionQueryDeleted(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	for n := byte(1); n <= 4; n++ {
		create(t, db, turtles, oid(n), `{"sightings": [{"country": "US"}]}`)
	}

	requireWrite(t, db, turtles, func(col *store.Collection) error { return col.Delete(oid(2)) })
	requireWrite(t, db, turtles, func(col *store.Collection) error { return col.Destroy(oid(3)) })
	require.Equal(t, ids(oid(1), oid(4)), query(t, db, turtles, "country", &options.Match{Value: "US"}), "deleted and destroyed objects must not be yielded")

	// Deleting in the same transaction as the query must not yield the deleted object.
	err := writeObject(t, db, turtles, func(col *store.Collection) error {
		require.NoError(t, col.Delete(oid(4)), "could not delete the object")
		require.Equal(t, ids(oid(1)), collect(t, col.Query("country", &options.Match{Value: "US"})), "an object deleted in the transaction must not be yielded")
		return nil
	})
	require.NoError(t, err, "the transaction must succeed")
}

// Checks that entries that do not point to a live object are skipped. The store never
// leaves such entries, so they are written directly: one for an object whose latest
// version is a tombstone and one for an object that was never stored.
func TestCollectionQueryStaleEntries(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	create(t, db, turtles, oid(1), `{"sightings": [{"country": "US"}]}`)
	putObjectVersions(t, db, turtles, oid(2), []byte(`{"sightings": [{"country": "US"}]}`), false, true)

	err := db.DB().Update(func(tx *bbolt.Tx) error {
		countryID := store.IndexID(turtles, "country")
		entries, err := index.OpenBucket(tx.Bucket(turtles[:]).Bucket(countryID[:]), metadata.INDEX)
		require.NoError(t, err, "could not open the index bucket")

		key, err := index.EncodeIndexKey(metadata.StringField, "US")
		require.NoError(t, err, "could not encode the key")
		require.NoError(t, entries.Put(key, oid(2)), "could not write the entry of the deleted object")
		require.NoError(t, entries.Put(key, oid(3)), "could not write the entry of the missing object")
		return nil
	})
	require.NoError(t, err, "could not write the stale entries")

	require.Equal(t, ids(oid(1)), query(t, db, turtles, "country", &options.Match{Value: "US"}), "entries of deleted and missing objects must be skipped")

	readCollection(t, db, turtles, func(col *store.Collection) any {
		iter := col.Query("country", nil)
		defer iter.Release()

		require.True(t, iter.Last(), "Last must skip the stale entries to find the live object")
		require.Equal(t, oid(1), iter.Key().ObjectID(), "the live object is the last one yielded")
		require.False(t, iter.Seek(oid(2).Bytes()), "Seek must not find a deleted object")
		return nil
	})
}

// Checks that the iterator moves in both directions, seeks to a yielded object, stays
// exhausted, and yields nothing once released.
func TestCollectionQueryIterator(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	create(t, db, turtles, oid(1), `{"length": 30}`)
	create(t, db, turtles, oid(2), `{"length": 10}`)
	create(t, db, turtles, oid(3), `{"length": 20}`)

	readCollection(t, db, turtles, func(col *store.Collection) any {
		iter := col.Query("length", nil)
		defer iter.Release()

		var backward []ulid.ULID
		for iter.Prev() {
			backward = append(backward, iter.Key().ObjectID())
		}
		require.Equal(t, ids(oid(1), oid(3), oid(2)), backward, "Prev as the first call must start at the last object")
		require.False(t, iter.Next(), "an exhausted iterator must stay exhausted")
		require.Nil(t, iter.Object(), "an exhausted iterator has no object")

		require.True(t, iter.First(), "First must move to the first object")
		require.Equal(t, oid(2), iter.Key().ObjectID(), "the first object has the lowest value")
		require.True(t, iter.Next(), "Next must move to the second object")
		require.Equal(t, oid(3), iter.Key().ObjectID(), "the second object has the second value")
		require.True(t, iter.Prev(), "Prev must move back to the first object")
		require.Equal(t, oid(2), iter.Key().ObjectID(), "Prev must return to the first object")

		require.True(t, iter.Last(), "Last must move to the last object")
		require.Equal(t, oid(1), iter.Key().ObjectID(), "the last object has the highest value")

		require.True(t, iter.Seek(oid(3).Bytes()), "Seek must find a yielded object")
		require.Equal(t, oid(3), iter.Key().ObjectID(), "Seek must position the iterator on the object")
		require.True(t, iter.Next(), "Next after Seek continues in index order")
		require.Equal(t, oid(1), iter.Key().ObjectID(), "the object after the sought one in index order")

		require.False(t, iter.Seek(oid(9).Bytes()), "Seek must not find an object that the query does not yield")
		require.Nil(t, iter.Key(), "a failed Seek leaves the iterator exhausted")
		require.False(t, iter.Seek([]byte{0x01}), "Seek with a key shorter than an object ID finds nothing")

		require.NoError(t, iter.Error(), "a query iterator has no errors")
		iter.Release()
		require.False(t, iter.First(), "a released iterator must not move")
		require.False(t, iter.Next(), "a released iterator must not move")
		require.False(t, iter.Prev(), "a released iterator must not move")
		require.False(t, iter.Last(), "a released iterator must not move")
		require.False(t, iter.Seek(oid(1).Bytes()), "a released iterator must not move")
		require.Nil(t, iter.Object(), "a released iterator has no object")
		return nil
	})
}

// Checks the errors of queries that cannot run, which are returned by an empty
// iterator.
func TestCollectionQueryErrors(t *testing.T) {
	db, turtles := openIndexedCollection(t)

	tests := []struct {
		name  string
		index any
		match *options.Match
		err   error
	}{
		{"unknown name", "species", nil, errors.ErrNoIndex},
		{"unknown ID", ulid.MakeSecure(), nil, errors.ErrNoIndex},
		{"invalid identifier", 42, nil, errors.ErrNoIndex},
		{"value and prefix", "tag", &options.Match{Value: "a", Prefix: "a"}, nil},
		{"value and range", "length", &options.Match{Value: int64(1), End: int64(2)}, nil},
		{"prefix and range", "tag", &options.Match{Prefix: "a", Start: "a"}, nil},
		{"wrong value type", "length", &options.Match{Value: "long"}, index.ErrValueType},
		{"prefix on int", "length", &options.Match{Prefix: int64(1)}, index.ErrNoPrefix},
		{"wrong range type", "seen", &options.Match{Start: "yesterday"}, errors.ErrIndexLookup},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			readCollection(t, db, turtles, func(col *store.Collection) any {
				iter := col.Query(tc.index, tc.match)
				defer iter.Release()

				require.False(t, iter.Next(), "a query that cannot run yields nothing")
				require.Error(t, iter.Error(), "the iterator must report why the query cannot run")

				// A nil err is a match that sets more than one kind of match.
				if tc.err == nil {
					var verrs errors.ValidationErrors
					require.True(t, errors.As(iter.Error(), &verrs), "an invalid match must return its validation errors")
				} else {
					require.ErrorIs(t, iter.Error(), tc.err, "the iterator must report why the query cannot run")
				}
				return nil
			})
		})
	}
}

func query(t *testing.T, db *store.Store, collectionID ulid.ULID, idx any, match *options.Match) []ulid.ULID {
	t.Helper()
	return readCollection(t, db, collectionID, func(col *store.Collection) []ulid.ULID {
		return collect(t, col.Query(idx, match))
	})
}

// Returns the object IDs that the iterator yields, and releases it.
func collect(t *testing.T, iter iterator.Iterator) (found []ulid.ULID) {
	t.Helper()
	defer iter.Release()

	for iter.Next() {
		found = append(found, iter.Key().ObjectID())
	}
	require.NoError(t, iter.Error(), "the query must succeed")
	return found
}
