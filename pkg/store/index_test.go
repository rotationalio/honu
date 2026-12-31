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
	require.Equal(t, metadata.IndexList{tag, length}, info.Indexes, "the indexes must be stored in the collection metadata")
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

// Checks that collections can have indexes with the same name, and that the indexes are
// independent: each has its own ID and entries, a unique index only rejects duplicates
// within its own collection, and dropping one leaves the other.
func TestCreateIndexSameNameInCollections(t *testing.T) {
	db := openCollectionsStore(t)
	turtles := &metadata.Collection{Name: "turtles"}
	require.NoError(t, db.New(turtles), "could not create the turtles collection")
	tortoises := &metadata.Collection{Name: "tortoises"}
	require.NoError(t, db.New(tortoises), "could not create the tortoises collection")

	// Both collections hold an object with the same tag before the index is created.
	create(t, db, turtles.ID, oid(1), `{"tag": "a"}`)
	create(t, db, tortoises.ID, oid(2), `{"tag": "a"}`)

	indexes := make(map[ulid.ULID]*metadata.Index, 2)
	for _, collection := range []*metadata.Collection{turtles, tortoises} {
		idx := &metadata.Index{Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}
		require.NoError(t, db.CreateIndex(collection.ID, idx), "an index must be created with a name used by another collection's index")
		require.Equal(t, store.IndexID(collection.ID, "tag"), idx.ID, "the ID must be derived from the collection that holds the index")
		indexes[collection.ID] = idx
	}
	require.NotEqual(t, indexes[turtles.ID].ID, indexes[tortoises.ID].ID, "indexes with the same name in different collections must have different IDs")

	require.Equal(t, ids(oid(1)), lookup(t, db, turtles.ID, "tag", "a"), "each index must hold only the objects of its own collection")
	require.Equal(t, ids(oid(2)), lookup(t, db, tortoises.ID, "tag", "a"), "each index must hold only the objects of its own collection")

	// A unique value is scoped to the collection: each collection holds the value once,
	// and a second object with it in the same collection is rejected.
	err := writeObject(t, db, tortoises.ID, func(col *store.Collection) error {
		return col.Create(&metadata.Metadata{ObjectID: oid(3), MIME: "application/json"}, []byte(`{"tag": "a"}`))
	})
	require.ErrorIs(t, err, errors.ErrUniqueConflict, "a unique index must reject a duplicate within its own collection")

	require.NoError(t, db.DropIndex(turtles.ID, "tag"), "could not drop the turtles index")
	requireNoIndexBucket(t, db, turtles.ID, indexes[turtles.ID].ID)
	require.Equal(t, ids(oid(2)), lookup(t, db, tortoises.ID, "tag", "a"), "dropping an index must not affect an index with the same name in another collection")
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

// Checks that an update to an index is accepted only if it changes nothing, and that
// the index is replaced by the stored index.
func TestUpdateIndex(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	tagID := store.IndexID(turtles, "tag")
	field := &metadata.Field{Name: "tag", Type: metadata.StringField}

	prev, err := db.Collection(turtles)
	require.NoError(t, err, "could not read the collection")

	t.Run("Unchanged", func(t *testing.T) {
		tests := []struct {
			name  string
			index any
			idx   *metadata.Index
		}{
			{"Empty", "tag", &metadata.Index{}},
			{"Same", "tag", &metadata.Index{ID: tagID, Name: "tag", Type: metadata.UNIQUE, Field: field}},
			{"ByID", tagID, &metadata.Index{Name: "tag"}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				require.NoError(t, db.UpdateIndex("turtles", tc.index, tc.idx), "an update that changes nothing must be accepted")
				require.Equal(t, &metadata.Index{ID: tagID, Name: "tag", Type: metadata.UNIQUE, Field: field}, tc.idx, "the index must be replaced by the stored index")
			})
		}
	})

	t.Run("Immutable", func(t *testing.T) {
		tests := []struct {
			name   string
			idx    *metadata.Index
			fields []string
		}{
			{"ID", &metadata.Index{ID: ulid.MakeSecure()}, []string{"id"}},
			{"Name", &metadata.Index{Name: "label"}, []string{"name"}},
			{"Type", &metadata.Index{Type: metadata.INDEX}, []string{"type"}},
			{"FieldName", &metadata.Index{Field: &metadata.Field{Name: "label", Type: metadata.StringField}}, []string{"field"}},
			{"FieldType", &metadata.Index{Field: &metadata.Field{Name: "tag", Type: metadata.IntField}}, []string{"field"}},
			{"Ref", &metadata.Index{Ref: &metadata.Field{Name: "tag", Type: metadata.StringField}}, []string{"ref"}},
			{"All", &metadata.Index{Name: "label", Type: metadata.INDEX, Field: &metadata.Field{Name: "label", Type: metadata.StringField}}, []string{"name", "type", "field"}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				err := db.UpdateIndex(turtles, "tag", tc.idx)
				require.ErrorIs(t, err, errors.ErrIndexImmutable, "changing an attribute of an index must be rejected")
				requireStatus(t, err, http.StatusBadRequest)

				var verrs errors.ValidationErrors
				require.True(t, errors.As(err, &verrs), "the changed attributes must be reported as validation errors")
				names := make([]string, 0, len(verrs))
				for _, verr := range verrs {
					names = append(names, verr.Field)
				}
				require.Equal(t, tc.fields, names, "every changed attribute must be reported")
			})
		}
	})

	var verrs errors.ValidationErrors
	require.True(t, errors.As(db.UpdateIndex(turtles, "tag", nil), &verrs), "a nil index must be rejected as a validation error")
	require.ErrorIs(t, db.UpdateIndex(turtles, "species", &metadata.Index{}), errors.ErrNoIndex, "an unknown index cannot be updated")
	require.ErrorIs(t, db.UpdateIndex("tortoises", "tag", &metadata.Index{}), errors.ErrNoCollection, "an index of an unknown collection cannot be updated")

	info, err := db.Collection(turtles)
	require.NoError(t, err, "could not read the collection")
	require.Equal(t, prev, info, "updating an index must not write a new version of the collection")
}

// Checks that reindexing restores the entries of index buckets that were emptied or
// lost, for one index and for every index of the collection.
func TestReindex(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	create(t, db, turtles, oid(1), `{"tag": "a", "length": 40}`)
	create(t, db, turtles, oid(2), `{"tag": "b", "length": 40}`)
	create(t, db, turtles, oid(3), `{"tag": "c", "length": 12}`)
	requireWrite(t, db, turtles, func(col *store.Collection) error { return col.Delete(oid(3)) })

	prev, err := db.Collection(turtles)
	require.NoError(t, err, "could not read the collection")

	// Emptying the tag bucket loses its entries, which reindexing the one index restores.
	emptyIndexBucket(t, db, turtles, store.IndexID(turtles, "tag"))
	require.Empty(t, lookup(t, db, turtles, "tag", "a"), "an emptied index must not answer lookups")
	require.NoError(t, db.Reindex("turtles", "tag"), "the index must be rebuilt by name")
	require.Equal(t, ids(oid(1)), lookup(t, db, turtles, "tag", "a"), "reindexing must restore the entries of the index")
	require.Equal(t, ids(oid(2)), lookup(t, db, turtles, "tag", "b"), "reindexing must restore every entry of the index")
	require.Empty(t, lookup(t, db, turtles, "tag", "c"), "reindexing must not index a deleted object")

	// A stale entry left in the bucket is removed by reindexing, which starts empty.
	create(t, db, turtles, oid(4), `{"tag": "d", "length": 12}`)
	requireWrite(t, db, turtles, func(col *store.Collection) error { return col.Destroy(oid(4)) })
	emptyIndexBucket(t, db, turtles, store.IndexID(turtles, "length"))
	deleteIndexBucket(t, db, turtles, store.IndexID(turtles, "tag"))
	require.NoError(t, db.Reindex(turtles, nil), "every index must be rebuilt")
	require.Equal(t, ids(oid(1)), lookup(t, db, turtles, "tag", "a"), "reindexing must recreate a missing bucket")
	require.Equal(t, ids(oid(1), oid(2)), lookup(t, db, turtles, "length", int64(40)), "reindexing every index must restore each of them")
	require.Empty(t, lookup(t, db, turtles, "length", int64(12)), "reindexing must not index destroyed or deleted objects")

	info, err := db.Collection(turtles)
	require.NoError(t, err, "could not read the collection")
	require.Equal(t, prev.Version, info.Version, "reindexing must not write a new version of the collection")

	require.ErrorIs(t, db.Reindex(turtles, "species"), errors.ErrNoIndex, "an unknown index cannot be rebuilt")
	require.ErrorIs(t, db.Reindex("tortoises", nil), errors.ErrNoCollection, "the indexes of an unknown collection cannot be rebuilt")
}

// Checks that a read-only store cannot create, update, drop, or rebuild indexes.
func TestIndexManagementReadOnly(t *testing.T) {
	conf := config.Config{
		PID:    uint32(testPID),
		Region: testRegion,
		Store:  config.StoreConfig{DataDir: t.TempDir()},
	}

	db, err := store.Open(&conf, filepath.Join(conf.Store.DataDir, "honu-test.db"))
	require.NoError(t, err, "could not open the store")
	require.NoError(t, db.New(&metadata.Collection{Name: "turtles"}), "could not create the collection")
	require.NoError(t, db.Close(), "could not close the store")

	conf.Store.ReadOnly = true
	readOnly, err := store.Open(&conf, filepath.Join(conf.Store.DataDir, "honu-test.db"))
	require.NoError(t, err, "could not open the store in read-only mode")
	defer readOnly.Close()

	idx := &metadata.Index{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}
	require.ErrorIs(t, readOnly.CreateIndex("turtles", idx), errors.ErrReadOnlyDB, "a read-only store must not create an index")
	require.ErrorIs(t, readOnly.UpdateIndex("turtles", "tag", idx), errors.ErrReadOnlyDB, "a read-only store must not update an index")
	require.ErrorIs(t, readOnly.DropIndex("turtles", "tag"), errors.ErrReadOnlyDB, "a read-only store must not drop an index")
	require.ErrorIs(t, readOnly.Reindex("turtles", nil), errors.ErrReadOnlyDB, "a read-only store must not rebuild indexes")
}

// Deletes every entry of the index bucket, simulating an index whose entries were lost.
func emptyIndexBucket(t *testing.T, db *store.Store, collectionID, indexID ulid.ULID) {
	t.Helper()
	deleteIndexBucket(t, db, collectionID, indexID)
	err := db.DB().Update(func(tx *bbolt.Tx) error {
		_, err := tx.Bucket(collectionID[:]).CreateBucket(indexID[:])
		return err
	})
	require.NoError(t, err, "could not recreate the index bucket")
}

// Deletes the index bucket, simulating an index whose bucket was lost.
func deleteIndexBucket(t *testing.T, db *store.Store, collectionID, indexID ulid.ULID) {
	t.Helper()
	err := db.DB().Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(collectionID[:]).DeleteBucket(indexID[:])
	})
	require.NoError(t, err, "could not delete the index bucket")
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
