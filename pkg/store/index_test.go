package store_test

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

// Checks that an index added to a collection that already holds objects answers
// lookups for its live objects, is stored in a new version of the collection, and is
// maintained by later writes.
func TestCreateIndex(t *testing.T) {
	db := openCollectionsStore(t)
	turtles := &metadata.Collection{Name: "turtles"}
	require.NoError(t, db.New(turtles), "could not create the collection")

	create(t, db, turtles.ID, oid(1), `{"tag": "a", "length": 40}`)
	create(t, db, turtles.ID, oid(2), `{"tag": "b", "length": 40}`)
	create(t, db, turtles.ID, oid(3), `{"tag": "c"}`)
	create(t, db, turtles.ID, oid(4), `{"tag": "d"}`)
	create(t, db, turtles.ID, oid(5), `{"length": 12}`)
	requireWrite(t, db, turtles.ID, func(col *store.Collection) error { return col.Delete(oid(3)) })
	requireWrite(t, db, turtles.ID, func(col *store.Collection) error { return col.Destroy(oid(4)) })

	prev, err := db.Collection("turtles")
	require.NoError(t, err, "could not read the collection")

	tag := &metadata.Index{ID: ulid.MakeSecure(), Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}
	require.NoError(t, db.CreateIndex("turtles", tag), "the index must be created on a collection with objects")
	require.Equal(t, store.IndexID(turtles.ID, "tag"), tag.ID, "the ID must be derived from the collection ID and the name, replacing the caller's")

	length := &metadata.Index{Name: "length", Type: metadata.INDEX, Field: &metadata.Field{Name: "length", Type: metadata.IntField}}
	require.NoError(t, db.CreateIndex(turtles.ID, length), "the index must be created with the collection identified by its ID")

	require.Equal(t, ids(oid(1)), lookup(t, db, turtles.ID, "tag", "a"), "the backfill must index existing objects")
	require.Equal(t, ids(oid(2)), lookup(t, db, turtles.ID, "tag", "b"), "the backfill must index every live object")
	require.Empty(t, lookup(t, db, turtles.ID, "tag", "c"), "a deleted object must not be indexed")
	require.Empty(t, lookup(t, db, turtles.ID, "tag", "d"), "a destroyed object must not be indexed")
	require.Equal(t, ids(oid(1), oid(2)), lookup(t, db, turtles.ID, "length", int64(40)), "a non-unique index must hold every object with the value")
	require.Equal(t, ids(oid(5)), lookup(t, db, turtles.ID, "length", int64(12)), "an object without the field of one index is still indexed by the others")

	info, err := db.Collection("turtles")
	require.NoError(t, err, "could not read the collection")
	require.Equal(t, []*metadata.Index{tag, length}, info.Indexes, "the indexes must be stored in the collection metadata")
	require.True(t, prev.Version.Scalar.Before(&info.Version.Scalar), "creating an index must write a new version of the collection")

	create(t, db, turtles.ID, oid(6), `{"tag": "f", "length": 40}`)
	require.Equal(t, ids(oid(6)), lookup(t, db, turtles.ID, "tag", "f"), "a created index must be maintained by later writes")
	err = writeObject(t, db, turtles.ID, func(col *store.Collection) error {
		return col.Create(&metadata.Metadata{ObjectID: oid(7), MIME: "application/json"}, []byte(`{"tag": "a"}`))
	})
	require.ErrorIs(t, err, errors.ErrUniqueConflict, "a created unique index must reject a duplicate value")
}

// Checks that stores that create the same index on the same collection derive the same
// ID, the same one as an index declared when the collection is created.
func TestCreateIndexSameID(t *testing.T) {
	declared := &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{
		{Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}},
	}}
	require.NoError(t, openStore(t, 8, testRegion).New(declared), "could not create the collection with an index")

	for _, pid := range []lamport.PID{11, 12} {
		db := openStore(t, pid, testRegion)
		require.NoError(t, db.New(&metadata.Collection{Name: "turtles"}), "could not create the collection")

		idx := &metadata.Index{Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}
		require.NoError(t, db.CreateIndex("turtles", idx), "could not create the index")
		require.Equal(t, declared.Indexes[0].ID, idx.ID, "every replica must derive the same ID for the same index")
	}
}

// Checks that an index is not created if any object cannot be indexed, and that
// nothing of it remains: no index in the collection metadata and no bucket.
func TestCreateIndexBackfillErrors(t *testing.T) {
	tests := []struct {
		name   string
		docs   map[ulid.ULID]string
		mime   string
		index  *metadata.Index
		err    error
		status int
	}{
		{
			name:   "UniqueViolation",
			docs:   map[ulid.ULID]string{oid(1): `{"tag": "a"}`, oid(2): `{"tag": "b"}`, oid(3): `{"tag": "a"}`},
			index:  &metadata.Index{Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}},
			err:    errors.ErrUniqueConflict,
			status: http.StatusConflict,
		},
		{
			name:   "WrongFieldType",
			docs:   map[ulid.ULID]string{oid(1): `{"length": 40}`, oid(2): `{"length": "long"}`},
			index:  &metadata.Index{Name: "length", Type: metadata.INDEX, Field: &metadata.Field{Name: "length", Type: metadata.IntField}},
			err:    errors.ErrUnindexableDocument,
			status: http.StatusUnprocessableEntity,
		},
		{
			name:   "NotJSON",
			docs:   map[ulid.ULID]string{oid(1): "a turtle"},
			mime:   "text/plain",
			index:  &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}},
			err:    errors.ErrUnindexableMIME,
			status: http.StatusUnsupportedMediaType,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := openCollectionsStore(t)
			turtles := &metadata.Collection{Name: "turtles"}
			require.NoError(t, db.New(turtles), "could not create the collection")

			mime := tc.mime
			if mime == "" {
				mime = "application/json"
			}

			for id, doc := range tc.docs {
				requireWrite(t, db, turtles.ID, func(col *store.Collection) error {
					return col.Create(&metadata.Metadata{ObjectID: id, MIME: mime}, []byte(doc))
				})
			}

			err := db.CreateIndex("turtles", tc.index)
			require.ErrorIs(t, err, tc.err, "the backfill must report why an object cannot be indexed")
			requireStatus(t, err, tc.status)

			var indexErr *errors.IndexError
			require.True(t, errors.As(err, &indexErr), "the error must name the index")
			require.Equal(t, tc.index.Name, indexErr.Index, "the error must name the index that was not created")

			info, err := db.Collection("turtles")
			require.NoError(t, err, "could not read the collection")
			require.Empty(t, info.Indexes, "an index whose backfill failed must not be stored")
			requireNoIndexBucket(t, db, turtles.ID, store.IndexID(turtles.ID, tc.index.Name))
		})
	}
}

// Checks that an index that cannot be added to a collection is rejected before
// anything is written.
func TestCreateIndexInvalid(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	field := &metadata.Field{Name: "name", Type: metadata.StringField}

	tests := []struct {
		name       string
		collection any
		index      *metadata.Index
		err        error
	}{
		{"Nil", "turtles", nil, nil},
		{"DuplicateName", "turtles", &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: field}, errors.ErrDuplicateIndex},
		{"InvalidName", "turtles", &metadata.Index{Name: "by name", Type: metadata.INDEX, Field: field}, errors.ErrNameChar},
		{"UnsupportedType", "turtles", &metadata.Index{Name: "name", Type: metadata.BLOOM, Field: field}, errors.ErrIndexType},
		{"NoField", "turtles", &metadata.Index{Name: "name", Type: metadata.INDEX}, errors.ErrIndexField},
		{"UnknownCollection", "tortoises", &metadata.Index{Name: "name", Type: metadata.INDEX, Field: field}, errors.ErrNoCollection},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := db.CreateIndex(tc.collection, tc.index)
			require.Error(t, err, "the index must be rejected")
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "the error must explain why the index was rejected")
			}

			if !errors.Is(err, errors.ErrNoCollection) {
				var verrs errors.ValidationErrors
				require.True(t, errors.As(err, &verrs), "an invalid index must be reported as validation errors")
			}
		})
	}

	info, err := db.Collection(turtles)
	require.NoError(t, err, "could not read the collection")
	require.Len(t, info.Indexes, 4, "a rejected index must not change the collection")
}

// Checks that a dropped index is removed from the collection metadata, that its bucket
// is deleted, and that writes no longer maintain it.
func TestDropIndex(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	create(t, db, turtles, oid(1), `{"tag": "a", "length": 40}`)

	prev, err := db.Collection(turtles)
	require.NoError(t, err, "could not read the collection")

	tagID := store.IndexID(turtles, "tag")
	require.NoError(t, db.DropIndex("turtles", "tag"), "the index must be dropped by name")
	require.NoError(t, db.DropIndex(turtles, store.IndexID(turtles, "country")), "the index must be dropped by ID")

	info, err := db.Collection(turtles)
	require.NoError(t, err, "could not read the collection")
	names := make([]string, 0, len(info.Indexes))
	for _, idx := range info.Indexes {
		names = append(names, idx.Name)
	}
	require.Equal(t, []string{"length", "seen"}, names, "the dropped indexes must be removed from the collection metadata")
	require.True(t, prev.Version.Scalar.Before(&info.Version.Scalar), "dropping an index must write a new version of the collection")
	requireNoIndexBucket(t, db, turtles, tagID)

	// The unique tag index no longer rejects a duplicate, and the remaining indexes are
	// still maintained.
	create(t, db, turtles, oid(2), `{"tag": "a", "length": 40}`)
	require.Equal(t, ids(oid(1), oid(2)), lookup(t, db, turtles, "length", int64(40)), "the remaining indexes must still be maintained")
	readCollection(t, db, turtles, func(col *store.Collection) any {
		_, err := col.Lookup("tag", "a")
		require.ErrorIs(t, err, errors.ErrNoIndex, "a dropped index must not answer lookups")
		return nil
	})

	// An index can be created again with the name of a dropped index.
	tag := &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}
	require.NoError(t, db.CreateIndex(turtles, tag), "an index must be created with the name of a dropped index")
	require.Equal(t, ids(oid(1), oid(2)), lookup(t, db, turtles, "tag", "a"), "the recreated index must be backfilled")

	require.ErrorIs(t, db.DropIndex(turtles, "species"), errors.ErrNoIndex, "an unknown index cannot be dropped")
	require.ErrorIs(t, db.DropIndex(turtles, ulid.MakeSecure()), errors.ErrNoIndex, "an unknown index ID cannot be dropped")
	require.ErrorIs(t, db.DropIndex("tortoises", "tag"), errors.ErrNoCollection, "an index of an unknown collection cannot be dropped")
}

// Checks that a read-only store cannot create or drop indexes.
func TestIndexManagementReadOnly(t *testing.T) {
	conf := config.Config{
		PID:    uint32(testPID),
		Region: testRegion,
		Store:  config.StoreConfig{DataPath: filepath.Join(t.TempDir(), "honu-test.db")},
	}

	db, err := store.Open(&conf)
	require.NoError(t, err, "could not open the store")
	require.NoError(t, db.New(&metadata.Collection{Name: "turtles"}), "could not create the collection")
	require.NoError(t, db.Close(), "could not close the store")

	conf.Store.ReadOnly = true
	readOnly, err := store.Open(&conf)
	require.NoError(t, err, "could not open the store in read-only mode")
	defer readOnly.Close()

	idx := &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}
	require.ErrorIs(t, readOnly.CreateIndex("turtles", idx), errors.ErrReadOnlyDB, "a read-only store must not create an index")
	require.ErrorIs(t, readOnly.DropIndex("turtles", "tag"), errors.ErrReadOnlyDB, "a read-only store must not drop an index")
}

// Requires that the collection bucket has no bucket for the index ID.
func requireNoIndexBucket(t *testing.T, db *store.Store, collectionID, indexID ulid.ULID) {
	t.Helper()
	err := db.DB().View(func(tx *bbolt.Tx) error {
		require.Nil(t, tx.Bucket(collectionID[:]).Bucket(indexID[:]), "the index bucket must not exist")
		return nil
	})
	require.NoError(t, err, "could not read the database")
}
