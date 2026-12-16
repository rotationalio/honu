package metadata_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	. "go.rtnl.ai/honu/pkg/metadata"
)

func TestNameIdentifiers(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		testCases := []string{
			"myVariable",
			"età",
			"你好",
			"_variable1",
			"_42",
			"a೬",
			"t0",
			"my_awesome_collection",
			"_my_protected_collection",
			"my-cool-collection",
			"ends-with-dash-",
			"ends_with_underscore_",
			"_starts_with_underscore",
			"élève",
			"Straße",
			"пример",
			"שלום",
			"こんにちは",
			"안녕하세요",
			"résumé",
			"naïve",
			"español",
			"über",
		}

		t.Run("Regex", func(t *testing.T) {
			for i, identifier := range testCases {
				err := ValidateNameRegex(identifier)
				require.NoError(t, err, "test case %d: expected no error for identifier %q", i, identifier)
			}
		})

		t.Run("CharLoop", func(t *testing.T) {
			for i, identifier := range testCases {
				err := ValidateName(identifier)
				require.NoError(t, err, "test case %d: expected no error for identifier %q", i, identifier)
			}
		})
	})

	t.Run("Invalid", func(t *testing.T) {
		testCases := []struct {
			identifier string
			expected   error
		}{
			{"", errors.ErrEmptyName},
			{"1variable", errors.ErrNameDigitStart},
			{"೬variable", errors.ErrNameDigitStart},
			{"variable name", errors.ErrNameChar},
			{"variable-name!", errors.ErrNameChar},
			{"-starts-with-dash", errors.ErrNameDigitStart},
			{"abc※def", errors.ErrNameChar},
			{"_🤩_", errors.ErrNameChar},
		}

		t.Run("Regex", func(t *testing.T) {
			for i, tc := range testCases {
				err := ValidateNameRegex(tc.identifier)
				require.Error(t, err, "test case %d: expected error for identifier %q", i, tc.identifier)
			}
		})

		t.Run("CharLoop", func(t *testing.T) {
			for i, tc := range testCases {
				err := ValidateName(tc.identifier)
				require.ErrorIs(t, err, tc.expected, "test case %d: expected error for identifier %q", i, tc.identifier)
			}
		})
	})
}

func BenchmarkNameIdentifiers(b *testing.B) {
	b.Run("Valid", func(b *testing.B) {
		s := "über_೬12-你好"

		b.Run("Regex", func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ValidateNameRegex(s)
			}
		})

		b.Run("CharLoop", func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ValidateName(s)
			}
		})
	})

	b.Run("Invalid", func(b *testing.B) {
		s := "_abcdefgeh-你好-123-※def"

		b.Run("Regex", func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ValidateNameRegex(s)
			}
		})

		b.Run("CharLoop", func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ValidateName(s)
			}
		})
	})
}

func TestCanonicalName(t *testing.T) {
	testCases := []struct {
		name     string
		input    string
		expected string
	}{
		{"Empty", "", ""},
		{"Lowercase", "reef", "reef"},
		{"Uppercase", "REEF", "reef"},
		{"MixedCase", "Reef_Turtles-2", "reef_turtles-2"},
		{"Composed", "\u00c9l\u00e8ve", "\u00e9l\u00e8ve"},
		{"Decomposed", "E\u0301le\u0300ve", "\u00e9l\u00e8ve"},
		{"KelvinSign", "\u212a" + "ing", "king"},
		{"NonLatin", "\u041f\u0420\u0418\u041c\u0415\u0420", "\u043f\u0440\u0438\u043c\u0435\u0440"},
		{"Uncased", "\u4f60\u597d", "\u4f60\u597d"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actual := CanonicalName(tc.input)
			require.Equal(t, tc.expected, actual, "expected the canonical form of %q", tc.input)
			require.Equal(t, actual, CanonicalName(actual), "expected the canonical form to be its own canonical form")
		})
	}
}

// The canonical form of a name is validated, so a name written with a base letter and a
// combining accent is valid, although a combining accent is not a letter by itself.
func TestValidateCanonicalName(t *testing.T) {
	for _, name := range []string{"E\u0301le\u0300ve", "REEF", "Reef"} {
		require.NoError(t, ValidateName(name), "expected %q to be valid in its canonical form", name)
		require.NoError(t, ValidateNameRegex(name), "expected %q to be valid in its canonical form with the regex", name)
	}

	require.ErrorIs(t, ValidateName("\u0301reef"), errors.ErrNameChar, "expected a leading combining accent to be invalid")
}

func TestCanonicalize(t *testing.T) {
	collection := &Collection{
		Name:    "Reef",
		Indexes: []*Index{{Name: "Country"}, nil, {Name: "TAG"}},
	}

	collection.Canonicalize()
	require.Equal(t, "reef", collection.Name, "expected the collection name to be canonical")
	require.Equal(t, "country", collection.Indexes[0].Name, "expected the first index name to be canonical")
	require.Nil(t, collection.Indexes[1], "expected a nil index to be skipped")
	require.Equal(t, "tag", collection.Indexes[2].Name, "expected the last index name to be canonical")
}

// Index names that differ only in case are the same name, so a collection cannot
// declare both.
func TestCollectionDuplicateIndexCase(t *testing.T) {
	field := &Field{Name: "tag", Type: StringField}
	collection := &Collection{Name: "reef", Indexes: []*Index{
		{Name: "tag", Type: UNIQUE, Field: field},
		{Name: "TAG", Type: UNIQUE, Field: field},
	}}

	err := collection.Validate()
	require.ErrorIs(t, err, errors.ErrDuplicateIndex, "expected index names that differ only in case to be duplicates")
}
