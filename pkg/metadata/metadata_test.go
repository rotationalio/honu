package metadata_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
