package index_test

import (
	"bytes"
	"encoding/hex"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/ulid"
)

// Checks that the keys of values that are listed in ascending order sort in the same
// order, whatever order the values are encoded in, so that scans over the keys return
// the values in order.
func TestEncodeIndexKeyOrder(t *testing.T) {
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		values    []any
	}{
		{"string", metadata.StringField, []any{"", "\x00", "\x00\x00", "\x00\x01", "\x01", "a", "a\x00", "a\x00b", "a\x01", "ab", "abc", "b", "\xff"}},
		{"blob", metadata.BlobField, []any{[]byte{}, []byte{0x00}, []byte{0x00, 0xff}, []byte{0x01}, []byte{0x01, 0x00}, []byte{0xfe}, []byte{0xff}, []byte{0xff, 0x00}}},
		{"ulid", metadata.ULIDField, []any{ulid.ULID{}, ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9"), ulid.MustParse("01JZ8V4X3B5N8R9T2K7M6P4Q1S"), ulid.MustParse("7ZZZZZZZZZZZZZZZZZZZZZZZZZ")}},
		{"uuid", metadata.UUIDField, []any{uuid.Nil(), uuid.MustParse("0f47ac10-58cc-4372-a567-0e02b2c3d479"), uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479"), uuid.Max()}},
		{"int", metadata.IntField, []any{int64(math.MinInt64), int64(-1 << 32), int64(-256), int64(-1), int64(0), int64(1), int64(255), int64(256), int64(1 << 40), int64(math.MaxInt64)}},
		{"uint", metadata.UIntField, []any{uint64(0), uint64(1), uint64(255), uint64(256), uint64(1 << 40), uint64(math.MaxUint64)}},
		{"float", metadata.FloatField, []any{math.Inf(-1), -math.MaxFloat64, -1e10, -1.5, -1.0, -math.SmallestNonzeroFloat64, 0.0, math.SmallestNonzeroFloat64, 0.5, 1.0, 1.5, 1e10, math.MaxFloat64, math.Inf(1)}},
		{"bool", metadata.BoolField, []any{false, true}},
		{"time", metadata.TimeField, []any{
			time.Unix(0, math.MinInt64),
			time.Date(1969, time.July, 20, 20, 17, 40, 0, time.UTC),
			time.Unix(0, -1),
			time.Unix(0, 0),
			time.Unix(0, 1),
			time.Date(2025, time.September, 16, 12, 0, 0, 0, time.UTC),
			time.Date(2025, time.September, 16, 12, 0, 0, 1, time.UTC),
			time.Unix(0, math.MaxInt64),
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			expected := make([][]byte, 0, len(tc.values))
			for _, value := range tc.values {
				key, err := index.EncodeIndexKey(tc.fieldType, value)
				require.NoError(t, err, "every value in the list must encode")
				expected = append(expected, key)
			}

			// Encode the values in a random order, then sort the keys as bbolt does.
			order := rand.Perm(len(tc.values))
			actual := make([][]byte, 0, len(tc.values))
			for _, i := range order {
				key, err := index.EncodeIndexKey(tc.fieldType, tc.values[i])
				require.NoError(t, err, "every value in the list must encode")
				actual = append(actual, key)
			}
			slices.SortFunc(actual, bytes.Compare)

			require.Equal(t, expected, actual, "the keys must sort in the order of the values")
			for i := 1; i < len(expected); i++ {
				require.Negative(t, bytes.Compare(expected[i-1], expected[i]), "distinct values must have distinct keys")
			}
		})
	}
}

// Checks the bytes of keys worked out by hand, so that the encoding is checked against
// its description and not only against itself.
func TestEncodeIndexKeyBytes(t *testing.T) {
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		value     any
		expected  string
	}{
		{"empty string", metadata.StringField, "", "0001"},
		{"string", metadata.StringField, "honu", "686f6e750001"},
		{"string with nul", metadata.StringField, "a\x00b", "6100ff620001"},
		{"empty blob", metadata.BlobField, []byte{}, "0001"},
		{"nil blob", metadata.BlobField, []byte(nil), "0001"},
		{"blob with nul", metadata.BlobField, []byte{0x00, 0x00}, "00ff00ff0001"},
		{"ulid", metadata.ULIDField, ulid.MustParse("7ZZZZZZZZZZZZZZZZZZZZZZZZZ"), "ffffffffffffffffffffffffffffffff"},
		{"uuid", metadata.UUIDField, uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479"), "f47ac10b58cc4372a5670e02b2c3d479"},
		{"int zero", metadata.IntField, int64(0), "8000000000000000"},
		{"int negative one", metadata.IntField, int64(-1), "7fffffffffffffff"},
		{"int min", metadata.IntField, int64(math.MinInt64), "0000000000000000"},
		{"uint", metadata.UIntField, uint64(300), "000000000000012c"},
		{"float zero", metadata.FloatField, 0.0, "8000000000000000"},
		{"float negative zero", metadata.FloatField, math.Copysign(0, -1), "8000000000000000"},
		{"float one", metadata.FloatField, 1.0, "bff0000000000000"},
		{"float negative one", metadata.FloatField, -1.0, "400fffffffffffff"},
		{"time epoch", metadata.TimeField, time.Unix(0, 0), "8000000000000000"},
		{"false", metadata.BoolField, false, "00"},
		{"true", metadata.BoolField, true, "01"},
		{"time zone", metadata.TimeField, time.Date(1970, time.January, 1, 1, 0, 0, 0, time.FixedZone("CET", 3600)), "8000000000000000"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key, err := index.EncodeIndexKey(tc.fieldType, tc.value)
			require.NoError(t, err, "the value must encode")
			require.Equal(t, tc.expected, hex.EncodeToString(key), "the key must have the bytes of the specified encoding")
		})
	}
}

func TestEncodeIndexKeyErrors(t *testing.T) {
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		value     any
		err       error
	}{
		{"vector", metadata.VectorField, []float64{1, 2}, index.ErrUnsupportedFieldType},
		{"unknown field type", metadata.UnknownField, "honu", index.ErrUnsupportedFieldType},
		{"bool type", metadata.BoolField, 1, index.ErrValueType},
		{"invalid field type", metadata.FieldType(42), "honu", index.ErrUnsupportedFieldType},
		{"string type", metadata.StringField, []byte("honu"), index.ErrValueType},
		{"blob type", metadata.BlobField, "honu", index.ErrValueType},
		{"ulid type", metadata.ULIDField, "01JZ8TZ0A1B2C3D4E5F6G7H8J9", index.ErrValueType},
		{"uuid type", metadata.UUIDField, ulid.ULID{}, index.ErrValueType},
		{"int type", metadata.IntField, 42, index.ErrValueType},
		{"uint type", metadata.UIntField, int64(42), index.ErrValueType},
		{"float type", metadata.FloatField, float32(1.5), index.ErrValueType},
		{"time type", metadata.TimeField, int64(0), index.ErrValueType},
		{"nil", metadata.StringField, nil, index.ErrValueType},
		{"NaN", metadata.FloatField, math.NaN(), index.ErrInvalidFloat},
		{"zero time", metadata.TimeField, time.Time{}, index.ErrTimeRange},
		{"time before range", metadata.TimeField, time.Unix(0, math.MinInt64).Add(-time.Nanosecond), index.ErrTimeRange},
		{"time after range", metadata.TimeField, time.Unix(0, math.MaxInt64).Add(time.Nanosecond), index.ErrTimeRange},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := index.EncodeIndexKey(tc.fieldType, tc.value)
			require.ErrorIs(t, err, tc.err, "a value that cannot be indexed must return an error")
		})
	}
}

func TestValueTypeError(t *testing.T) {
	_, err := index.EncodeIndexKey(metadata.IntField, "42")
	require.ErrorIs(t, err, index.ErrValueType, "a value of the wrong type must be reported as ErrValueType")

	var target *index.ValueTypeError
	require.ErrorAs(t, err, &target, "the error must expose the field type and the value")
	require.Equal(t, metadata.IntField, target.FieldType, "the error must report the field type")
	require.Equal(t, "42", target.Value, "the error must report the value")
	require.EqualError(t, err, "value does not match the type of the indexed field: string is not a INT value", "the message must name the go type and the field type")
}

func TestEncodePrefix(t *testing.T) {
	keys := make(map[string][]byte)
	for _, s := range []string{"a", "a\x00", "a\x00b", "ab", "abc", "b"} {
		key, err := index.EncodeIndexKey(metadata.StringField, s)
		require.NoError(t, err, "the value must encode")
		keys[s] = key
	}

	tests := []struct {
		prefix  string
		matches []string
	}{
		{"", []string{"a", "a\x00", "a\x00b", "ab", "abc", "b"}},
		{"a", []string{"a", "a\x00", "a\x00b", "ab", "abc"}},
		{"a\x00", []string{"a\x00", "a\x00b"}},
		{"ab", []string{"ab", "abc"}},
		{"abc", []string{"abc"}},
		{"abcd", nil},
		{"c", nil},
	}

	for _, tc := range tests {
		t.Run(hex.EncodeToString([]byte(tc.prefix)), func(t *testing.T) {
			prefix, err := index.EncodePrefix(metadata.StringField, tc.prefix)
			require.NoError(t, err, "a string prefix must encode")

			var matches []string
			for s, key := range keys {
				if bytes.HasPrefix(key, prefix) {
					matches = append(matches, s)
				}
			}
			slices.Sort(matches)
			require.Equal(t, tc.matches, matches, "the prefix must match the keys of exactly the values that begin with it")
		})
	}

	t.Run("blob", func(t *testing.T) {
		prefix, err := index.EncodePrefix(metadata.BlobField, []byte{0x00, 0x01})
		require.NoError(t, err, "a blob prefix must encode")
		require.Equal(t, "00ff01", hex.EncodeToString(prefix), "a blob prefix is its escaped bytes without the terminator")
	})

	t.Run("fixed length", func(t *testing.T) {
		_, err := index.EncodePrefix(metadata.IntField, int64(1))
		require.ErrorIs(t, err, index.ErrNoPrefix, "prefixes are not supported on fixed length keys")
	})

	t.Run("wrong type", func(t *testing.T) {
		_, err := index.EncodePrefix(metadata.StringField, 1)
		require.ErrorIs(t, err, index.ErrValueType, "a prefix must have the go type of the field")
	})
}
