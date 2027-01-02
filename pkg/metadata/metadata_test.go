package metadata_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	. "go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

func TestMetadata(t *testing.T) {
	// Compute the static size of the Metadata struct
	var staticSize int
	staticSize += 16 + 16     // ObjectID and CollectionID (ULIDs) are fixed length.
	staticSize += 2           // Version and SchemaVersion not nil bool
	staticSize += 1           // Length of MIME
	staticSize += 16 + 16 + 1 // Owner, Group, and Permissions (ULIDs and uint8)
	staticSize += 2           // Length of ACL and WriteRegions lists
	staticSize += 3           // Publisher, Encryption, and Compression not nil bool
	staticSize += 1           // Flags
	staticSize += 2           // Created, and Modified (time.Time)

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "Metadata",
		Fixture:     "metadata.json",
		StaticSize:  staticSize,
		FixtureSize: 401,
		New:         func() TestObject { return &Metadata{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}

func TestMetadataKey(t *testing.T) {
	var obj *Metadata
	loadFixture(t, "metadata.json", &obj)

	key := obj.Key()
	require.Equal(t, obj.ObjectID, key.ObjectID())
	require.Equal(t, obj.Version.Scalar, key.Version())
}

func TestMetadataTombstone(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	scalar := lamport.Scalar{PID: 3, VID: 7}

	meta := &Metadata{
		ObjectID:     ulid.MakeSecure(),
		CollectionID: ulid.MakeSecure(),
		Version: &Version{
			Scalar:  scalar,
			Region:  region.DEVELOPMENT,
			Created: created,
		},
		Schema:       &SchemaVersion{Name: "duck", Major: 1},
		MIME:         "application/json",
		Owner:        ulid.MakeSecure(),
		Group:        ulid.MakeSecure(),
		Permissions:  0x7,
		ACL:          []*AccessControl{{ClientID: ulid.MakeSecure(), Permissions: 0x1}},
		WriteRegions: region.Regions{region.DEVELOPMENT},
		Publisher:    &Publisher{PublisherID: ulid.MakeSecure()},
		Encryption:   &Encryption{},
		Compression:  &Compression{},
		Flags:        0x3,
		Created:      created,
		Modified:     created,
	}

	orig := *meta
	staleKey := meta.Key()

	meta.Tombstone(lamport.PID(8), region.DEVELOPMENT)

	// The version follows the previous version and is a tombstone.
	require.Equal(t, lamport.Scalar{PID: 8, VID: 8}, meta.Version.Scalar, "expected the tombstone to be the next version for the PID")
	require.Equal(t, &scalar, meta.Version.Parent, "expected the parent of the tombstone to be the previous version")
	require.Equal(t, region.DEVELOPMENT, meta.Version.Region, "expected the tombstone to be stamped with the region")
	require.True(t, meta.Version.Tombstone, "expected the version to be a tombstone")
	require.True(t, meta.IsTombstone(), "expected the metadata to be a tombstone")
	require.False(t, meta.IsDestroyed(), "expected a tombstone not to be a destroy marker")
	require.True(t, meta.Modified.Equal(meta.Version.Created), "expected the modification time to be the time of the tombstone")
	require.Equal(t, scalar, orig.Version.Scalar, "expected the previous version not to be modified")

	// Essential fields are kept.
	require.Equal(t, orig.ObjectID, meta.ObjectID, "expected the object ID to be kept")
	require.Equal(t, orig.CollectionID, meta.CollectionID, "expected the collection ID to be kept")
	require.Equal(t, orig.Owner, meta.Owner, "expected the owner to be kept")
	require.Equal(t, orig.Group, meta.Group, "expected the group to be kept")
	require.True(t, meta.Created.Equal(created), "expected the creation time to be kept")

	// Non-essential fields are removed.
	require.Nil(t, meta.Schema, "expected the schema to be removed")
	require.Empty(t, meta.MIME, "expected the MIME type to be removed")
	require.Zero(t, meta.Permissions, "expected the permissions to be removed")
	require.Nil(t, meta.ACL, "expected the ACL to be removed")
	require.Nil(t, meta.WriteRegions, "expected the write regions to be removed")
	require.Nil(t, meta.Publisher, "expected the publisher to be removed")
	require.Nil(t, meta.Encryption, "expected the encryption to be removed")
	require.Nil(t, meta.Compression, "expected the compression to be removed")
	require.Zero(t, meta.Flags, "expected the flags to be removed")

	// The cached key must be for the tombstone version, not the previous version.
	require.NotEqual(t, staleKey, meta.Key(), "expected the cached key to be cleared")
	require.Equal(t, meta.Version.Scalar, meta.Key().Version(), "expected the key to be for the tombstone version")
}

func TestMetadataDestroy(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	tests := []struct {
		name      string
		tombstone bool
	}{
		{name: "Live", tombstone: false},
		{name: "Deleted", tombstone: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scalar := lamport.Scalar{PID: 3, VID: 7}
			meta := &Metadata{
				ObjectID:     ulid.MakeSecure(),
				CollectionID: ulid.MakeSecure(),
				Version:      &Version{Scalar: scalar, Region: region.DEVELOPMENT, Tombstone: tc.tombstone, Created: created},
				MIME:         "application/json",
				Owner:        ulid.MakeSecure(),
				Created:      created,
				Modified:     created,
			}
			owner := meta.Owner
			require.False(t, meta.IsDestroyed(), "expected the version before the destroy not to be a destroy marker")

			meta.Destroy(lamport.PID(8), region.DEVELOPMENT)

			require.Equal(t, lamport.Scalar{PID: 8, VID: 8}, meta.Version.Scalar, "expected the destroy marker to be the next version for the PID")
			require.Equal(t, &scalar, meta.Version.Parent, "expected the parent of the destroy marker to be the previous version")
			require.True(t, meta.Version.Tombstone, "expected the destroy marker to be a tombstone")
			require.True(t, meta.Version.Destroyed, "expected the destroy marker to be flagged as destroyed")
			require.True(t, meta.IsTombstone(), "expected a destroy marker to be a tombstone")
			require.True(t, meta.IsDestroyed(), "expected the metadata to be a destroy marker")
			require.Empty(t, meta.MIME, "expected the destroy marker to remove non-essential fields like a tombstone")
			require.Equal(t, owner, meta.Owner, "expected the destroy marker to keep essential fields like a tombstone")
			require.Equal(t, meta.Version.Scalar, meta.Key().Version(), "expected the key to be for the destroy marker")
		})
	}
}

// Unset times are left out of the JSON of the metadata types rather than written as
// Go's zero time, and the zero time written by older replicas still decodes as an
// unset time (sc-42114).
func TestOmitZeroTimes(t *testing.T) {
	tests := []struct {
		name  string
		value any
		empty func() any
		keys  []string
	}{
		{"Metadata", &Metadata{MIME: "application/json"}, func() any { return &Metadata{} }, []string{"created", "modified"}},
		{"Collection", &Collection{Name: "ducks"}, func() any { return &Collection{} }, []string{"created", "modified"}},
		{"Version", &Version{Scalar: lamport.Scalar{PID: 8, VID: 12}}, func() any { return &Version{} }, []string{"created"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(tc.value)
			require.NoError(t, err, "the value must encode as JSON")

			fields := make(map[string]json.RawMessage)
			require.NoError(t, json.Unmarshal(data, &fields), "the JSON must be an object")
			for _, key := range tc.keys {
				require.NotContains(t, fields, key, "an unset time must be left out of the JSON")
			}

			out := tc.empty()
			require.NoError(t, json.Unmarshal(data, out), "the JSON without times must decode")
			require.Equal(t, tc.value, out, "the value must round trip without its unset times")

			// Older replicas write the zero time; it must decode as an unset time.
			for _, key := range tc.keys {
				fields[key] = json.RawMessage(`"0001-01-01T00:00:00Z"`)
			}
			data, err = json.Marshal(fields)
			require.NoError(t, err, "could not encode the JSON with zero times")

			out = tc.empty()
			require.NoError(t, json.Unmarshal(data, out), "the zero time must decode")
			require.Equal(t, tc.value, out, "the zero time must decode as an unset time")
		})
	}

	// A set time is still written.
	created := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)
	data, err := json.Marshal(&Collection{Name: "ducks", Created: created, Modified: created})
	require.NoError(t, err, "the collection must encode as JSON")
	require.Contains(t, string(data), `"created":"2026-12-14T09:30:00Z"`, "a set creation time must be written")
	require.Contains(t, string(data), `"modified":"2026-12-14T09:30:00Z"`, "a set modification time must be written")
}

func TestOmitZeroTimesMsgpack(t *testing.T) {
	type msgpackable interface {
		msgp.Marshaler
		msgp.Unmarshaler
	}

	tests := []struct {
		name  string
		value msgpackable
		empty func() msgpackable
		keys  []string
	}{
		{"Collection", &Collection{Name: "ducks"}, func() msgpackable { return &Collection{} }, []string{"created", "modified"}},
		{"Version", &Version{Scalar: lamport.Scalar{PID: 8, VID: 12}}, func() msgpackable { return &Version{} }, []string{"created"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := tc.value.MarshalMsg(nil)
			require.NoError(t, err, "the value must encode as msgpack")

			fields := msgpackKeys(t, data)
			for _, key := range tc.keys {
				require.NotContains(t, fields, key, "an unset time must be left out of the msgpack")
			}

			out := tc.empty()
			_, err = out.UnmarshalMsg(data)
			require.NoError(t, err, "the msgpack without times must decode")
			require.Equal(t, tc.value, out, "the value must round trip without its unset times")

			// Older encodings write the zero time; it must decode as an unset time.
			sz, rest, err := msgp.ReadMapHeaderBytes(data)
			require.NoError(t, err, "the msgpack must be a map")

			data = msgp.AppendMapHeader(nil, sz+uint32(len(tc.keys)))
			data = append(data, rest...)
			for _, key := range tc.keys {
				data = msgp.AppendString(data, key)
				data = msgp.AppendTime(data, time.Time{})
			}

			out = tc.empty()
			_, err = out.UnmarshalMsg(data)
			require.NoError(t, err, "the zero time must decode")
			require.Equal(t, tc.value, out, "the zero time must decode as an unset time")
		})
	}

	// A set time is still written and round trips.
	created := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)
	collection := &Collection{Name: "ducks", Created: created, Modified: created}
	data, err := collection.MarshalMsg(nil)
	require.NoError(t, err, "the collection must encode as msgpack")

	fields := msgpackKeys(t, data)
	require.Contains(t, fields, "created", "a set creation time must be written")
	require.Contains(t, fields, "modified", "a set modification time must be written")

	out := &Collection{}
	_, err = out.UnmarshalMsg(data)
	require.NoError(t, err, "the collection must decode from msgpack")
	require.Equal(t, collection, out, "the set times must round trip")
}

// msgpackKeys returns the keys of the top level msgpack map in data.
func msgpackKeys(t *testing.T, data []byte) []string {
	t.Helper()
	sz, rest, err := msgp.ReadMapHeaderBytes(data)
	require.NoError(t, err, "the msgpack must be a map")

	keys := make([]string, 0, sz)
	for range sz {
		var key []byte
		key, rest, err = msgp.ReadMapKeyZC(rest)
		require.NoError(t, err, "could not read a msgpack map key")
		keys = append(keys, string(key))

		rest, err = msgp.Skip(rest)
		require.NoError(t, err, "could not skip a msgpack map value")
	}
	return keys
}

// Empty lists and byte slices are left out of msgpack whether they are nil or not, as
// they are left out of JSON, so that a client can encode the same bytes from the JSON.
func TestOmitEmptyListsMsgpack(t *testing.T) {
	tests := []struct {
		name  string
		unset msgp.Marshaler
		empty msgp.Marshaler
		set   msgp.Marshaler
		keys  []string
	}{
		{
			"Collection",
			&Collection{},
			&Collection{ACL: AccessList{}, WriteRegions: RegionList{}, Indexes: IndexList{}},
			&Collection{ACL: AccessList{{}}, WriteRegions: RegionList{region.DEVELOPMENT}, Indexes: IndexList{{}}},
			[]string{"acl", "write_regions", "indexes"},
		},
		{
			"Database",
			&Database{},
			&Database{ACL: AccessList{}, WriteRegions: RegionList{}},
			&Database{ACL: AccessList{{}}, WriteRegions: RegionList{region.DEVELOPMENT}},
			[]string{"acl", "write_regions"},
		},
		{
			"Peer",
			&Peer{},
			&Peer{Addresses: AddressList{}},
			&Peer{Addresses: AddressList{"honu:3264"}},
			[]string{"addresses"},
		},
		{
			"Encryption",
			&Encryption{},
			&Encryption{EncryptionKey: Bytes{}, HMACSecret: Bytes{}, Signature: Bytes{}},
			&Encryption{EncryptionKey: Bytes{1}, HMACSecret: Bytes{2}, Signature: Bytes{3}},
			[]string{"encryption_key", "hmac_secret", "signature"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			unset, err := tc.unset.MarshalMsg(nil)
			require.NoError(t, err, "a value with nil slices must encode as msgpack")

			empty, err := tc.empty.MarshalMsg(nil)
			require.NoError(t, err, "a value with empty slices must encode as msgpack")
			require.Equal(t, unset, empty, "empty and nil slices must encode as the same bytes")

			set, err := tc.set.MarshalMsg(nil)
			require.NoError(t, err, "a value with set slices must encode as msgpack")

			omitted, written := msgpackKeys(t, empty), msgpackKeys(t, set)
			for _, key := range tc.keys {
				require.NotContains(t, omitted, key, "an empty slice must be left out of the msgpack")
				require.Contains(t, written, key, "a set slice must be written")
			}
		})
	}
}
