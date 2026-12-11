package metadata_test

import (
	"testing"

	"go.rtnl.ai/honu/pkg/metadata"
)

func TestVersion(t *testing.T) {
	var staticSize int
	staticSize += 1 + 1 // Scalar PID and VID (zero valued uvarints)
	staticSize += 1     // Region (zero valued uvarint)
	staticSize += 1     // Parent not nil bool
	staticSize += 1     // Tombstone bool
	staticSize += 1     // Destroyed bool
	staticSize += 1     // Created (zero valued time)

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "Version",
		Fixture:     "version.json",
		StaticSize:  staticSize,
		FixtureSize: 20,
		New:         func() TestObject { return &metadata.Version{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)

}
