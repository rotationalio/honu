package object_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

func TestObject(t *testing.T) {
	meta, data := loadObjectFixture(t)

	obj, err := object.Marshal(meta, data)
	require.NoError(t, err, "could not marshal object")

	require.Len(t, obj, 1265, "unexpected length of encoded object")
	require.Equal(t, object.StorageVersion, obj.StorageVersion())

	ometa, err := obj.Metadata()
	require.NoError(t, err, "could not decode metadata")
	require.Equal(t, meta, ometa, "metadata not correctly serialized")

	key, err := obj.Key()
	require.NoError(t, err, "could not decode key from object")
	require.True(t, bytes.Equal(ometa.Key()[:], key[:]), "object key did not match metadata key")

	odata, err := obj.Data()
	require.NoError(t, err, "could not decode data")
	require.Equal(t, data, odata, "data not correctly serialized")

	require.False(t, obj.Tombstone(), "object should not be a tombstone")
}

// Regression test: Tombstone used to treat any object with empty data as deleted, so
// an empty document could not be stored. The tombstone flag in the version metadata
// now decides whether an object is a tombstone, regardless of its data.
func TestTombstone(t *testing.T) {
	tests := []struct {
		name      string
		tombstone bool
		nilVers   bool
		data      []byte
		expected  bool
	}{
		{name: "Document", data: []byte(`{"color":"green"}`), expected: false},
		{name: "EmptyDocument", data: []byte{}, expected: false},
		{name: "NilDocument", data: nil, expected: false},
		{name: "Tombstone", tombstone: true, data: nil, expected: true},
		{name: "TombstoneWithData", tombstone: true, data: []byte(`{"color":"green"}`), expected: true},
		{name: "NoVersion", nilVers: true, data: nil, expected: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			meta, _ := loadObjectFixture(t)
			if tc.nilVers {
				meta.Version = nil
			} else {
				meta.Version.Tombstone = tc.tombstone
			}

			obj, err := object.Marshal(meta, tc.data)
			require.NoError(t, err, "could not marshal object")
			require.Equal(t, tc.expected, obj.Tombstone(), "expected the tombstone flag in the version metadata to decide if the object is a tombstone")

			// The data and metadata must still decode, so that the tombstone check does
			// not depend on reading the data length.
			odata, err := obj.Data()
			require.NoError(t, err, "could not decode data")
			if len(tc.data) == 0 {
				require.Empty(t, odata, "expected empty data to decode as empty")
			} else {
				require.Equal(t, tc.data, odata, "expected the data to round trip")
			}

			ometa, err := obj.Metadata()
			require.NoError(t, err, "could not decode metadata")
			require.Equal(t, tc.expected, ometa.IsTombstone(), "expected the decoded metadata to agree with the tombstone check")
		})
	}
}

func TestDestroyed(t *testing.T) {
	tests := []struct {
		name      string
		tombstone bool
		destroyed bool
		nilVers   bool
		expected  bool
	}{
		{name: "Live", expected: false},
		{name: "Tombstone", tombstone: true, expected: false},
		{name: "DestroyMarker", tombstone: true, destroyed: true, expected: true},
		{name: "DestroyedWithoutTombstone", destroyed: true, expected: false},
		{name: "NoVersion", nilVers: true, expected: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			meta, _ := loadObjectFixture(t)
			if tc.nilVers {
				meta.Version = nil
			} else {
				meta.Version.Tombstone = tc.tombstone
				meta.Version.Destroyed = tc.destroyed
			}

			obj, err := object.Marshal(meta, nil)
			require.NoError(t, err, "could not marshal object")
			require.Equal(t, tc.expected, obj.Destroyed(), "expected only a tombstone flagged as destroyed to be a destroy marker")

			ometa, err := obj.Metadata()
			require.NoError(t, err, "could not decode metadata")
			require.Equal(t, tc.expected, ometa.IsDestroyed(), "expected the decoded metadata to agree with the destroyed check")
		})
	}
}

func TestNil(t *testing.T) {
	obj := object.Object(nil)
	require.Equal(t, uint8(0), obj.StorageVersion())

	_, err := obj.Metadata()
	require.ErrorIs(t, err, object.ErrBadVersion)

	_, err = obj.Data()
	require.ErrorIs(t, err, object.ErrBadVersion)

	require.False(t, obj.Tombstone())
	require.False(t, obj.Destroyed(), "expected a nil object not to be a destroy marker")
}

func TestMalformed(t *testing.T) {
	meta, data := loadObjectFixture(t)
	obj, err := object.Marshal(meta, data)
	require.NoError(t, err, "could not marshal object")

	// A data length that runs past the end of the object must not cause a panic.
	overrun := object.Object([]byte{object.StorageVersion, 0x7f, 0x01, 0x02})

	tests := []struct {
		name string
		obj  object.Object
	}{
		{name: "VersionOnly", obj: object.Object([]byte{object.StorageVersion})},
		{name: "DataOverrun", obj: overrun},
		{name: "TruncatedMetadata", obj: obj[:len(obj)-len(obj)/2]},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.NotPanics(t, func() {
				_, err := tc.obj.Metadata()
				require.Error(t, err, "expected malformed metadata not to decode")
			}, "expected decoding malformed metadata not to panic")

			require.NotPanics(t, func() {
				require.False(t, tc.obj.Tombstone(), "expected a malformed object not to be a tombstone")
				require.False(t, tc.obj.Destroyed(), "expected a malformed object not to be a destroy marker")
			}, "expected the tombstone check on a malformed object not to panic")
		})
	}

	t.Run("DataLength", func(t *testing.T) {
		for _, o := range []object.Object{object.Object([]byte{object.StorageVersion}), overrun} {
			_, err := o.Data()
			require.ErrorIs(t, err, object.ErrMalformed, "expected an object without a valid data length to be malformed")
		}
	})
}

// Checks that WithoutData keeps the metadata, empties the document, and gives the same
// bytes as marshaling the metadata without data, and that it rejects objects it
// cannot read.
func TestWithoutData(t *testing.T) {
	meta, data := loadObjectFixture(t)

	for _, doc := range [][]byte{data, nil} {
		obj, err := object.Marshal(meta, doc)
		require.NoError(t, err, "could not marshal object")

		empty, err := obj.WithoutData()
		require.NoError(t, err, "could not remove the document")

		expected, err := object.Marshal(meta, nil)
		require.NoError(t, err, "could not marshal object without data")
		require.Equal(t, expected, empty, "expected the bytes of the object marshaled without data")

		odata, err := empty.Data()
		require.NoError(t, err, "could not read the data of the object without data")
		require.Empty(t, odata, "expected no document")

		ometa, err := empty.Metadata()
		require.NoError(t, err, "could not decode the metadata of the object without data")
		require.Equal(t, meta, ometa, "expected the metadata to be kept")

		require.Equal(t, ometa.Key(), mustKey(t, empty), "expected the key to be kept")
	}

	t.Run("Copy", func(t *testing.T) {
		obj, err := object.Marshal(meta, data)
		require.NoError(t, err, "could not marshal object")

		empty, err := obj.WithoutData()
		require.NoError(t, err, "could not remove the document")

		empty[len(empty)-1] ^= 0xff
		odata, err := obj.Data()
		require.NoError(t, err, "the original object must still be readable")
		require.Equal(t, data, odata, "changing the copy must not change the original object")
	})

	t.Run("Errors", func(t *testing.T) {
		_, err := object.Object(nil).WithoutData()
		require.ErrorIs(t, err, object.ErrBadVersion, "an empty object has no storage version")

		_, err = object.Object([]byte{0x42, 0x00}).WithoutData()
		require.ErrorIs(t, err, object.ErrBadVersion, "an unknown storage version cannot be read")

		_, err = object.Object([]byte{object.StorageVersion, 0x7f, 0x01}).WithoutData()
		require.ErrorIs(t, err, object.ErrMalformed, "a data length past the end of the object is malformed")
	})
}

func mustKey(t *testing.T, obj object.Object) keys.Key {
	t.Helper()
	key, err := obj.Key()
	require.NoError(t, err, "could not read the key of the object")
	return key
}

func loadObjectFixture(t *testing.T) (*metadata.Metadata, []byte) {
	var meta *metadata.Metadata
	loadFixture(t, "metadata.json", &meta)

	data, err := os.ReadFile("testdata/data.json")
	require.NoError(t, err, "could not read testdata/data.json")

	return meta, data
}

func loadFixture(t *testing.T, name string, v any) {
	path := filepath.Join("testdata", name)
	f, err := os.Open(path)
	require.NoError(t, err, "could not open %s", path)
	defer f.Close()

	err = json.NewDecoder(f).Decode(v)
	require.NoError(t, err, "could not decode %s", path)
}

func TestParseID(t *testing.T) {
	expected := ulid.MakeSecure()
	id, err := object.ParseID(expected.String())
	require.NoError(t, err, "expected a ULID to parse as an object ID")
	require.Equal(t, expected, id, "expected the parsed object ID")

	for _, value := range []string{"", "ducks", "01M9K085GVYA344QNPMG43KKN", ulid.Zero.String()} {
		id, err := object.ParseID(value)
		require.ErrorIs(t, err, errors.ErrInvalidObjectID, "expected %q not to parse as an object ID", value)
		require.Equal(t, ulid.Zero, id, "expected a zero ID when parsing fails")
	}
}
