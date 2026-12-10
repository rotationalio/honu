package metadata_test

import (
	"testing"

	"go.rtnl.ai/honu/pkg/metadata"
)

func TestSchemaVersion(t *testing.T) {
	var staticSize int
	staticSize += 1 // Length of name string
	staticSize += 3 // Major, Minor, Patch (all uint32)

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "SchemaVersion",
		Fixture:     "schema.json",
		StaticSize:  staticSize,
		FixtureSize: 11,
		New:         func() TestObject { return &metadata.SchemaVersion{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}
