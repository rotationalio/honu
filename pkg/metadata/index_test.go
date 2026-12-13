package metadata_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/metadata"
)

func TestIndex(t *testing.T) {
	// Compute the static size of the Index struct
	var staticSize int
	staticSize += 16 // ID (ULID) is fixed length.
	staticSize += 1  // Length of Name
	staticSize += 1  // Type (uint8) is fixed length.
	staticSize += 2  // Field and Ref not nil

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "Index",
		Fixture:     "index.json",
		StaticSize:  staticSize,
		FixtureSize: 77,
		New:         func() TestObject { return &metadata.Index{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}

func TestIndexType(t *testing.T) {
	testCase := &TestEnumCase{
		Name: "IndexType",
		Values: []TestEnum{
			metadata.IndexTypeUnknown,
			metadata.UNIQUE,
			metadata.INDEX,
			metadata.FOREIGN_KEY,
			metadata.VECTOR,
			metadata.SEARCH,
			metadata.BLOOM,
		},
		Strings: []string{
			"UNKNOWN",
			"UNIQUE",
			"INDEX",
			"FOREIGN_KEY",
			"VECTOR",
			"SEARCH",
			"BLOOM",
		},
		Unknowns: "UNKNOWN",
		ICase:    true,
		ISpace:   true,
		Parse:    func(s string) (TestEnum, error) { return metadata.ParseIndexType(s) },
		New:      func(i uint8) Serializable { val := metadata.IndexType(i); return &val },
	}

	t.Run("String", testCase.TestString)
	t.Run("StringBounds", testCase.TestStringBounds)
	t.Run("Parse", testCase.TestParse)
	t.Run("JSON", testCase.TestJSON)
}

// Regression test: the enums must be written to JSON as their names even when they are
// not addressable, e.g. when marshaled directly or as a field of a struct value, which
// a MarshalJSON method with a pointer receiver is not called for.
func TestEnumMarshalJSONValue(t *testing.T) {
	tests := []struct {
		name     string
		value    any
		expected string
	}{
		{"IndexType", metadata.UNIQUE, `"UNIQUE"`},
		{"FieldType", metadata.BoolField, `"BOOL"`},
		{"EncryptionAlgorithm", metadata.AES256_GCM, `"AES256_GCM"`},
		{"CompressionAlgorithm", metadata.GZIP, `"GZIP"`},
		{"Index value", metadata.Index{Name: "verified", Type: metadata.INDEX}, `{"id":"00000000000000000000000000","name":"verified","type":"INDEX","field":null,"ref":null}`},
		{"Compression value", metadata.Compression{Algorithm: metadata.BROTLI}, `{"algorithm":"BROTLI"}`},
		{"Encryption value", metadata.Encryption{EncryptionAlgorithm: metadata.AES128_GCM}, `{"encryption_algorithm":"AES128_GCM"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(tc.value)
			require.NoError(t, err, "the value must marshal")
			require.JSONEq(t, tc.expected, string(data), "enums must be written as their names")
		})
	}
}
