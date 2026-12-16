package metadata_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/lani/golden"
	"go.rtnl.ai/honu/pkg/metadata"
)

func TestCollection(t *testing.T) {
	// Compute the static size of the Collection struct
	var staticSize int
	staticSize += 16          // ID (ULID) is fixed length.
	staticSize += 1           // Length of Name
	staticSize += 1           // Version not nil bool
	staticSize += 16 + 16 + 1 // Owner, Group, and Permissions (ULIDs and uint8)
	staticSize += 2           // Length of ACL and WriteRegions lists
	staticSize += 4           // Publisher, Schema, Encryption, and Compression not nil bool
	staticSize += 1           // Flags
	staticSize += 1           // Length of Indexes list
	staticSize += 2           // Created, and Modified (time.Time)

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "Collection",
		Fixture:     "collection.json",
		StaticSize:  staticSize,
		FixtureSize: 377,
		New:         func() TestObject { return &metadata.Collection{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}

// Every database, collection, and index golden vector round trips through msgpack
// without loss, so a msgpack client receives the same values as a lani or JSON client.
func TestMsgpackGoldenVectors(t *testing.T) {
	tests := 0
	for _, vector := range golden.Vectors() {
		var in, out msgp.Marshaler
		switch vector.Type {
		case golden.TypeCollection:
			in, out = vector.Value.(*metadata.Collection), &metadata.Collection{}
		case golden.TypeIndex:
			in, out = vector.Value.(*metadata.Index), &metadata.Index{}
		case golden.TypeDatabase:
			in, out = vector.Value.(*metadata.Database), &metadata.Database{}
		default:
			continue
		}

		tests++
		t.Run(vector.Name, func(t *testing.T) {
			data, err := in.MarshalMsg(nil)
			require.NoError(t, err, "the vector must encode as msgpack")

			rest, err := out.(msgp.Unmarshaler).UnmarshalMsg(data)
			require.NoError(t, err, "the msgpack encoding must decode")
			require.Empty(t, rest, "the decoding must consume the whole encoding")
			require.Equal(t, in, out, "the vector must round trip through msgpack without loss")
		})
	}
	require.NotZero(t, tests, "expected database, collection, and index golden vectors to test")
}
