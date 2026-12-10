package object_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/object"
)

func TestObject(t *testing.T) {
	meta, data := loadObjectFixture(t)

	obj, err := object.Marshal(meta, data)
	require.NoError(t, err, "could not marshal object")

	require.Len(t, obj, 1264, "unexpected length of encoded object")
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

func TestTombstone(t *testing.T) {
	meta, _ := loadObjectFixture(t)

	obj, err := object.Marshal(meta, nil)
	require.NoError(t, err, "could not marshal object")

	require.True(t, obj.Tombstone(), "object should be a tombstone")

	odata, err := obj.Data()
	require.NoError(t, err, "could not decode data")
	require.Nil(t, odata, "data not correctly serialized")
}

func TestNil(t *testing.T) {
	obj := object.Object(nil)
	require.Equal(t, uint8(0), obj.StorageVersion())

	_, err := obj.Metadata()
	require.ErrorIs(t, err, object.ErrBadVersion)

	_, err = obj.Data()
	require.ErrorIs(t, err, object.ErrBadVersion)

	require.False(t, obj.Tombstone())
}

func TestMalformed(t *testing.T) {
	obj := object.Object([]byte{0x01})

	_, err := obj.Metadata()
	require.ErrorIs(t, err, object.ErrMalformed)

	_, err = obj.Data()
	require.ErrorIs(t, err, object.ErrMalformed)

	require.False(t, obj.Tombstone())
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
