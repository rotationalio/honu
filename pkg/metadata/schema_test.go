package metadata_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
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

func TestParseSchemaVersion(t *testing.T) {
	tests := []struct {
		value    string
		expected *metadata.SchemaVersion
	}{
		{"vasp@1.2.3", &metadata.SchemaVersion{Name: "vasp", Major: 1, Minor: 2, Patch: 3}},
		{"trisa.gds.models.v1beta1.VASP@0.0.0", &metadata.SchemaVersion{Name: "trisa.gds.models.v1beta1.VASP"}},
		{"name@with@at@4.5.6", &metadata.SchemaVersion{Name: "name@with@at", Major: 4, Minor: 5, Patch: 6}},
		{"vasp@4294967295.0.0", &metadata.SchemaVersion{Name: "vasp", Major: 4294967295}},
		{"vasp", nil},
		{"vasp@", nil},
		{"@1.2.3", nil},
		{"vasp@1.2", nil},
		{"vasp@1.2.3.4", nil},
		{"vasp@a.b.c", nil},
		{"vasp@-1.0.0", nil},
		{"vasp@4294967296.0.0", nil},
	}

	for _, tc := range tests {
		t.Run(tc.value, func(t *testing.T) {
			schema, err := metadata.ParseSchemaVersion(tc.value)
			if tc.expected == nil {
				require.ErrorIs(t, err, errors.ErrInvalidSchema, "expected %q not to parse as a schema version", tc.value)
				require.Nil(t, schema, "expected no schema version when parsing fails")
				return
			}

			require.NoError(t, err, "expected %q to parse as a schema version", tc.value)
			require.Equal(t, tc.expected, schema, "expected the parsed schema version")
			require.Equal(t, tc.value, schema.String(), "expected String to format the schema version as it was parsed")
		})
	}
}
