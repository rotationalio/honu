package store_test

import (
	"encoding/hex"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

// Index IDs are stored on disk, so the derivation must never change. These fixed
// values catch a change to the hash input, the byte order, or the top bit.
func TestIndexID(t *testing.T) {
	turtles := store.CollectionID("turtles")
	tortoises := store.CollectionID("tortoises")

	tests := []struct {
		collection ulid.ULID
		name       string
		expected   string
	}{
		{turtles, "tag", "d7b316f2846c5687b489d2409ae3263a"},
		{turtles, "country", "8b27cd2427d6a825b04109e1c057354b"},
		{tortoises, "tag", "ee13162d3a8a8e88144d4930f3aa43c8"},
	}

	seen := make(map[ulid.ULID]struct{}, len(tests))
	for _, tc := range tests {
		id := store.IndexID(tc.collection, tc.name)
		require.Equal(t, id, store.IndexID(tc.collection, tc.name), "the ID must be deterministic")
		require.Equal(t, byte(0x80), id[0]&0x80, "the top bit of the ID must be set")
		require.Equal(t, tc.expected, hex.EncodeToString(id[:]), "the derived ID of %q must never change", tc.name)

		_, dup := seen[id]
		require.False(t, dup, "indexes with different names or collections must have different IDs")
		seen[id] = struct{}{}
	}
}

// Checks that the indexes of a new collection are validated before the collection is
// created, and that valid indexes get derived IDs and buckets.
func TestNewCollectionIndexes(t *testing.T) {
	field := func(name string, ft metadata.FieldType) *metadata.Field {
		return &metadata.Field{Name: name, Type: ft}
	}

	invalid := []struct {
		name    string
		indexes []*metadata.Index
		err     error
	}{
		{"nil index", []*metadata.Index{nil}, errors.ErrIndexField},
		{"empty name", []*metadata.Index{{Type: metadata.INDEX, Field: field("a", metadata.StringField)}}, errors.ErrEmptyName},
		{"invalid name", []*metadata.Index{{Name: "by tag", Type: metadata.INDEX, Field: field("a", metadata.StringField)}}, errors.ErrNameChar},
		{"duplicate name", []*metadata.Index{
			{Name: "tag", Type: metadata.INDEX, Field: field("a", metadata.StringField)},
			{Name: "tag", Type: metadata.UNIQUE, Field: field("b", metadata.StringField)},
		}, errors.ErrDuplicateIndex},
		{"unknown type", []*metadata.Index{{Name: "tag", Field: field("a", metadata.StringField)}}, errors.ErrIndexType},
		{"foreign key", []*metadata.Index{{Name: "tag", Type: metadata.FOREIGN_KEY, Field: field("a", metadata.StringField)}}, errors.ErrIndexType},
		{"bloom", []*metadata.Index{{Name: "tag", Type: metadata.BLOOM, Field: field("a", metadata.StringField)}}, errors.ErrIndexType},
		{"no field", []*metadata.Index{{Name: "tag", Type: metadata.INDEX}}, errors.ErrIndexField},
		{"empty field name", []*metadata.Index{{Name: "tag", Type: metadata.INDEX, Field: field("", metadata.StringField)}}, errors.ErrIndexField},
		{"empty path key", []*metadata.Index{{Name: "tag", Type: metadata.INDEX, Field: field("a..b", metadata.StringField)}}, errors.ErrIndexField},
		{"trailing dot", []*metadata.Index{{Name: "tag", Type: metadata.INDEX, Field: field("a.", metadata.StringField)}}, errors.ErrIndexField},
		{"unknown field type", []*metadata.Index{{Name: "tag", Type: metadata.INDEX, Field: field("a", metadata.UnknownField)}}, errors.ErrIndexField},
		{"vector field", []*metadata.Index{{Name: "tag", Type: metadata.INDEX, Field: field("a", metadata.VectorField)}}, errors.ErrIndexField},
	}

	db := openCollectionsStore(t)
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := db.New(&metadata.Collection{Name: "turtles", Indexes: tc.indexes})
			require.ErrorIs(t, err, tc.err, "the invalid index must be rejected")

			exists, err := db.Has("turtles")
			require.NoError(t, err, "could not check for the collection")
			require.False(t, exists, "a collection with an invalid index must not be created")
		})
	}

	t.Run("valid", func(t *testing.T) {
		turtles := &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{
			{ID: ulid.MakeSecure(), Name: "tag", Type: metadata.UNIQUE, Field: field("tag", metadata.StringField)},
			{Name: "country", Type: metadata.INDEX, Field: field("sightings.country", metadata.StringField)},
		}}
		require.NoError(t, db.New(turtles), "the collection with valid indexes must be created")

		for _, idx := range turtles.Indexes {
			require.Equal(t, store.IndexID(turtles.ID, idx.Name), idx.ID, "the index ID must be derived from the collection ID and the index name")
		}

		stored, err := db.Collection("turtles")
		require.NoError(t, err, "could not read the collection")
		require.Equal(t, turtles.Indexes, stored.Indexes, "the indexes must be stored with their IDs")

		err = db.DB().View(func(tx *bbolt.Tx) error {
			for _, idx := range turtles.Indexes {
				require.NotNil(t, tx.Bucket(turtles.ID[:]).Bucket(idx.ID[:]), "the bucket of index %q must be created", idx.Name)
			}
			return nil
		})
		require.NoError(t, err, "could not check the index buckets")
	})
}

// Checks that index entries follow every write: creates, updates, deletes, restores,
// recreations, and destroys add and remove exactly the entries of the latest live
// version of each object.
func TestIndexMaintenance(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	a, b, c := oid(1), oid(2), oid(3)

	// a and b share a country; c has no tag, so it has no entry in the tag index.
	create(t, db, turtles, a, `{"tag": "a", "sightings": [{"country": "US"}, {"country": "MX"}], "length": 150}`)
	create(t, db, turtles, b, `{"tag": "b", "sightings": [{"country": "US"}], "length": -5}`)
	create(t, db, turtles, c, `{"sightings": {"country": "CR"}, "length": 30}`)
	v1 := latestVersion(t, db, turtles, a)

	require.Equal(t, ids(a), lookup(t, db, turtles, "tag", "a"), "the unique index maps the tag to its object")
	require.Equal(t, ids(a, b), lookup(t, db, turtles, "country", "US"), "the index maps a shared value to every object with it")
	require.Equal(t, ids(a), lookup(t, db, turtles, "country", "MX"), "each array element is indexed")
	require.Equal(t, ids(c), lookup(t, db, turtles, "country", "CR"), "a nested field of an object is indexed")
	require.Equal(t, ids(b, c, a), lookupRange(t, db, turtles, "length", nil, nil), "a range scan returns objects in value order")
	require.Equal(t, ids(b, c), lookupRange(t, db, turtles, "length", int64(-5), int64(150)), "the range includes start and excludes end")

	t.Run("update", func(t *testing.T) {
		update(t, db, turtles, a, `{"tag": "a2", "sightings": [{"country": "CA"}], "length": 150}`)
		require.Empty(t, lookup(t, db, turtles, "tag", "a"), "the old tag is removed")
		require.Equal(t, ids(a), lookup(t, db, turtles, "tag", "a2"), "the new tag is added")
		require.Equal(t, ids(b), lookup(t, db, turtles, "country", "US"), "removed array elements are removed")
		require.Empty(t, lookup(t, db, turtles, "country", "MX"), "removed array elements are removed")
		require.Equal(t, ids(a), lookup(t, db, turtles, "country", "CA"), "added array elements are added")
		require.Equal(t, ids(a), lookup(t, db, turtles, "length", int64(150)), "an unchanged value keeps its entry")

		update(t, db, turtles, a, `{"tag": "a2", "length": 150}`)
		require.Equal(t, ids(a), lookup(t, db, turtles, "tag", "a2"), "an object can keep its own unique value")
		require.Empty(t, lookup(t, db, turtles, "country", "CA"), "a field removed from the document is removed")
	})

	t.Run("delete", func(t *testing.T) {
		requireWrite(t, db, turtles, func(col *store.Collection) error { return col.Delete(b) })
		require.Empty(t, lookup(t, db, turtles, "tag", "b"), "a deleted object has no entries")
		require.Empty(t, lookup(t, db, turtles, "country", "US"), "a deleted object has no entries")
		require.Equal(t, ids(c, a), lookupRange(t, db, turtles, "length", nil, nil), "a deleted object has no entries")

		create(t, db, turtles, oid(4), `{"tag": "b"}`)
		require.Equal(t, ids(oid(4)), lookup(t, db, turtles, "tag", "b"), "the unique value of a deleted object can be reused")
	})

	t.Run("recreate", func(t *testing.T) {
		create(t, db, turtles, b, `{"tag": "b2", "sightings": [{"country": "US"}]}`)
		require.Equal(t, ids(b), lookup(t, db, turtles, "tag", "b2"), "a recreated object is indexed again")
		require.Equal(t, ids(b), lookup(t, db, turtles, "country", "US"), "a recreated object is indexed again")
	})

	t.Run("restore", func(t *testing.T) {
		requireWrite(t, db, turtles, func(col *store.Collection) error {
			_, err := col.Restore(a, v1)
			return err
		})
		require.Equal(t, ids(a), lookup(t, db, turtles, "tag", "a"), "the restored version's values are indexed")
		require.Empty(t, lookup(t, db, turtles, "tag", "a2"), "the replaced version's values are removed")
		require.Equal(t, ids(a, b), lookup(t, db, turtles, "country", "US"), "the restored version's values are indexed")
		require.Equal(t, ids(a), lookup(t, db, turtles, "country", "MX"), "the restored version's values are indexed")
	})

	t.Run("destroy", func(t *testing.T) {
		requireWrite(t, db, turtles, func(col *store.Collection) error { return col.Destroy(a) })
		require.Empty(t, lookup(t, db, turtles, "tag", "a"), "a destroyed object has no entries")
		require.Equal(t, ids(b), lookup(t, db, turtles, "country", "US"), "a destroyed object has no entries")
		require.Empty(t, lookup(t, db, turtles, "country", "MX"), "a destroyed object has no entries")

		requireWrite(t, db, turtles, func(col *store.Collection) error { return col.Destroy(b) })
		require.Empty(t, lookup(t, db, turtles, "country", "US"), "destroying a deleted and recreated object removes its entries")
	})

	t.Run("msgpack", func(t *testing.T) {
		seen := time.Date(2026, time.December, 13, 9, 30, 0, 0, time.UTC)
		data, err := msgp.AppendIntf(nil, map[string]any{"tag": "packed", "length": uint64(42), "seen": seen})
		require.NoError(t, err, "the msgpack fixture must encode")

		meta := &metadata.Metadata{ObjectID: oid(5), MIME: "application/msgpack"}
		requireWrite(t, db, turtles, func(col *store.Collection) error { return col.Create(meta, data) })
		require.Equal(t, ids(oid(5)), lookup(t, db, turtles, "tag", "packed"), "msgpack documents are indexed")
		require.Equal(t, ids(oid(5)), lookup(t, db, turtles, "length", int64(42)), "msgpack integers are indexed")
		require.Equal(t, ids(oid(5)), lookup(t, db, turtles, "seen", seen), "msgpack times are indexed")
	})
}

// Checks that a write that violates a unique index is rejected with a conflict and
// changes nothing, not even within the transaction that attempted it.
func TestIndexUniqueConflict(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	a, b := oid(1), oid(2)
	create(t, db, turtles, a, `{"tag": "a", "sightings": [{"country": "US"}]}`)
	create(t, db, turtles, b, `{"tag": "b", "sightings": [{"country": "MX"}]}`)
	bVersion := latestVersion(t, db, turtles, b)

	writes := []struct {
		name  string
		write func(*store.Collection) error
	}{
		{"create", func(col *store.Collection) error {
			meta := &metadata.Metadata{ObjectID: oid(3), MIME: "application/json"}
			return col.Create(meta, []byte(`{"tag": "a", "sightings": [{"country": "CR"}]}`))
		}},
		{"update", func(col *store.Collection) error {
			meta := &metadata.Metadata{ObjectID: b, MIME: "application/json"}
			return col.Update(meta, []byte(`{"tag": "a", "sightings": [{"country": "CR"}]}`), nil)
		}},
		{"array element", func(col *store.Collection) error {
			meta := &metadata.Metadata{ObjectID: oid(3), MIME: "application/json"}
			return col.Create(meta, []byte(`{"tag": ["c", "a"], "sightings": [{"country": "CR"}]}`))
		}},
	}

	for _, tc := range writes {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := db.Begin(nil)
			require.NoError(t, err, "could not begin a write transaction")
			defer tx.Rollback()

			col, err := tx.Collection(turtles)
			require.NoError(t, err, "could not open the collection")

			err = tc.write(col)
			require.ErrorIs(t, err, errors.ErrUniqueConflict, "a second object with a unique value is a conflict")
			require.ErrorIs(t, err, index.ErrUniqueViolation, "the cause is the unique violation")
			requireStatus(t, err, http.StatusConflict)

			var indexErr *errors.IndexError
			require.True(t, errors.As(err, &indexErr), "the error must be an IndexError")
			require.Equal(t, "tag", indexErr.Index, "the error must name the unique index")

			var statusErr *api.StatusError
			require.True(t, errors.As(err, &statusErr), "the error must carry an HTTP status")
			require.Equal(t, `index "tag": another object already has the value of the unique index`, statusErr.Reply.Error, "the reply sent to the client must name the index")

			// The rejected write must not have changed anything in this transaction.
			found, err := col.Lookup("tag", "a")
			require.NoError(t, err, "could not look up the tag")
			require.Equal(t, ids(a), found, "the unique index keeps its object")

			found, err = col.Lookup("country", "CR")
			require.NoError(t, err, "could not look up the country")
			require.Empty(t, found, "the other indexes of a rejected write are unchanged")

			found, err = col.Lookup("country", "MX")
			require.NoError(t, err, "could not look up the country")
			require.Equal(t, ids(b), found, "the entries of an updated object are kept")

			require.False(t, col.Has(oid(3)), "a rejected create stores no object")
			meta, err := col.Metadata(b, nil)
			require.NoError(t, err, "could not read the updated object")
			require.Equal(t, bVersion, meta.Version.Scalar, "a rejected update stores no version")
		})
	}
}

// Checks that documents that cannot be indexed are rejected without being stored:
// documents of other media types, malformed documents, and values of the wrong type.
func TestIndexUnindexableDocuments(t *testing.T) {
	db, turtles := openIndexedCollection(t)

	tests := []struct {
		name   string
		mime   string
		data   string
		err    error
		status int
	}{
		{"text", "text/plain", `tag: a`, errors.ErrUnindexableMIME, http.StatusUnsupportedMediaType},
		{"no media type", "", `{"tag": "a"}`, errors.ErrUnindexableMIME, http.StatusUnsupportedMediaType},
		{"malformed json", "application/json", `{"tag": `, errors.ErrUnindexableDocument, http.StatusUnprocessableEntity},
		{"wrong type", "application/json", `{"tag": 42}`, index.ErrValueType, http.StatusUnprocessableEntity},
		{"wrong element type", "application/json", `{"length": [1, "two"]}`, index.ErrValueType, http.StatusUnprocessableEntity},
		{"bad time", "application/json", `{"length": 1, "seen": "not a time"}`, index.ErrValueType, http.StatusUnprocessableEntity},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			meta := &metadata.Metadata{ObjectID: oid(1), MIME: tc.mime}
			err := writeObject(t, db, turtles, func(col *store.Collection) error { return col.Create(meta, []byte(tc.data)) })
			require.ErrorIs(t, err, tc.err, "the document must be rejected for the expected reason")
			requireStatus(t, err, tc.status)

			exists := readCollection(t, db, turtles, func(col *store.Collection) bool { return col.Has(oid(1)) })
			require.False(t, exists, "a rejected document is not stored")
		})
	}

	t.Run("value type error", func(t *testing.T) {
		meta := &metadata.Metadata{ObjectID: oid(1), MIME: "application/json"}
		err := writeObject(t, db, turtles, func(col *store.Collection) error { return col.Create(meta, []byte(`{"length": "long"}`)) })

		var indexErr *errors.IndexError
		require.True(t, errors.As(err, &indexErr), "the error must be an IndexError")
		require.Equal(t, "length", indexErr.Index, "the error must name the index")
		require.EqualError(t, err, `[422] index "length": value does not match the type of the indexed field: string is not a INT value`, "the message must name the index and the cause")

		var typeErr *index.ValueTypeError
		require.True(t, errors.As(err, &typeErr), "the error must wrap the ValueTypeError")
		require.Equal(t, metadata.IntField, typeErr.FieldType, "the error must name the field type")
	})

	t.Run("collection without indexes", func(t *testing.T) {
		plain := &metadata.Collection{Name: "plain"}
		require.NoError(t, db.New(plain), "could not create the collection")

		meta := &metadata.Metadata{ObjectID: oid(1), MIME: "text/plain"}
		err := writeObject(t, db, plain.ID, func(col *store.Collection) error { return col.Create(meta, []byte("tag: a")) })
		require.NoError(t, err, "a collection without indexes stores any media type")
	})
}

// Checks the errors of lookups by unknown indexes and with values of the wrong type,
// and prefix lookups on string fields.
func TestIndexLookups(t *testing.T) {
	db, turtles := openIndexedCollection(t)
	create(t, db, turtles, oid(1), `{"tag": "cart"}`)
	create(t, db, turtles, oid(2), `{"tag": "cat"}`)
	create(t, db, turtles, oid(3), `{"tag": "dog"}`)

	readCollection(t, db, turtles, func(col *store.Collection) any {
		found, err := col.LookupPrefix("tag", "ca")
		require.NoError(t, err, "could not look up the prefix")
		require.Equal(t, ids(oid(1), oid(2)), found, "the prefix lookup returns matching values in value order")

		_, err = col.Lookup("species", "turtle")
		require.ErrorIs(t, err, errors.ErrNoIndex, "an unknown index cannot be looked up")
		_, err = col.LookupPrefix("species", "turtle")
		require.ErrorIs(t, err, errors.ErrNoIndex, "an unknown index cannot be looked up")
		_, err = col.LookupRange("species", nil, nil)
		require.ErrorIs(t, err, errors.ErrNoIndex, "an unknown index cannot be looked up")

		_, err = col.Lookup("length", "long")
		require.ErrorIs(t, err, errors.ErrIndexLookup, "a value of the wrong type cannot be looked up")
		require.ErrorIs(t, err, index.ErrValueType, "the cause is the value type")
		requireStatus(t, err, http.StatusBadRequest)

		_, err = col.LookupPrefix("length", int64(1))
		require.ErrorIs(t, err, index.ErrNoPrefix, "only strings and blobs have prefix lookups")
		_, err = col.LookupRange("length", "a", nil)
		require.ErrorIs(t, err, errors.ErrIndexLookup, "a start of the wrong type cannot be looked up")
		_, err = col.LookupRange("length", nil, "z")
		require.ErrorIs(t, err, errors.ErrIndexLookup, "an end of the wrong type cannot be looked up")
		return nil
	})
}

// Creates a collection with a unique tag, a country index over an array of objects, an
// int length index, and a time index, and returns the store and the collection ID.
func openIndexedCollection(t *testing.T) (*store.Store, ulid.ULID) {
	t.Helper()
	db := openCollectionsStore(t)
	turtles := &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{
		{Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}},
		{Name: "country", Type: metadata.INDEX, Field: &metadata.Field{Name: "sightings.country", Type: metadata.StringField}},
		{Name: "length", Type: metadata.INDEX, Field: &metadata.Field{Name: "length", Type: metadata.IntField}},
		{Name: "seen", Type: metadata.INDEX, Field: &metadata.Field{Name: "seen", Type: metadata.TimeField}},
	}}
	require.NoError(t, db.New(turtles), "could not create the indexed collection")
	return db, turtles.ID
}

func create(t *testing.T, db *store.Store, collectionID, id ulid.ULID, doc string) {
	t.Helper()
	meta := &metadata.Metadata{ObjectID: id, MIME: "application/json"}
	requireWrite(t, db, collectionID, func(col *store.Collection) error { return col.Create(meta, []byte(doc)) })
}

func update(t *testing.T, db *store.Store, collectionID, id ulid.ULID, doc string) {
	t.Helper()
	meta := &metadata.Metadata{ObjectID: id, MIME: "application/json"}
	requireWrite(t, db, collectionID, func(col *store.Collection) error { return col.Update(meta, []byte(doc), nil) })
}

func requireWrite(t *testing.T, db *store.Store, collectionID ulid.ULID, write func(*store.Collection) error) {
	t.Helper()
	require.NoError(t, writeObject(t, db, collectionID, write), "the write must be accepted by the indexes")
}

func latestVersion(t *testing.T, db *store.Store, collectionID, id ulid.ULID) (version lamport.Scalar) {
	t.Helper()
	return readCollection(t, db, collectionID, func(col *store.Collection) lamport.Scalar {
		meta, err := col.Metadata(id, nil)
		require.NoError(t, err, "could not read the object")
		return meta.Version.Scalar
	})
}

func lookup(t *testing.T, db *store.Store, collectionID ulid.ULID, name string, value any) []ulid.ULID {
	t.Helper()
	return readCollection(t, db, collectionID, func(col *store.Collection) []ulid.ULID {
		found, err := col.Lookup(name, value)
		require.NoError(t, err, "could not look up the value")
		return found
	})
}

func lookupRange(t *testing.T, db *store.Store, collectionID ulid.ULID, name string, start, end any) []ulid.ULID {
	t.Helper()
	return readCollection(t, db, collectionID, func(col *store.Collection) []ulid.ULID {
		found, err := col.LookupRange(name, start, end)
		require.NoError(t, err, "could not look up the range")
		return found
	})
}

// Checks that the error is sent to the client with the HTTP status.
func requireStatus(t *testing.T, err error, status int) {
	t.Helper()
	var statusErr *api.StatusError
	require.True(t, errors.As(err, &statusErr), "the error must carry an HTTP status")
	require.Equal(t, status, statusErr.Code, "the error must have the expected HTTP status")
}

// Returns an object ID that sorts by n.
func oid(n byte) ulid.ULID {
	id := ulid.ULID{0x01}
	id[len(id)-1] = n
	return id
}

func ids(oids ...ulid.ULID) []ulid.ULID {
	if len(oids) == 0 {
		return nil
	}
	return oids
}
