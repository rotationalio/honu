package metadata_test

import (
	"testing"

	"go.rtnl.ai/honu/pkg/metadata"
)

func TestPublisher(t *testing.T) {
	// Compute the static size of the Encryption struct
	var staticSize int
	staticSize += 16 + 16 // PublisherID and ClientID (both ULID)
	staticSize += 1       // Length of IPAddress
	staticSize += 1       // Length of UserAgent

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "Publisher",
		Fixture:     "publisher.json",
		StaticSize:  staticSize,
		FixtureSize: 59,
		New:         func() TestObject { return &metadata.Publisher{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}
