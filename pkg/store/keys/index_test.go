package keys_test

import (
	"encoding/hex"
	"math"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/require"

	. "go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

// Checks the bytes of the key of each type of value, worked out by hand.
func TestIndex(t *testing.T) {
	tests := []struct {
		name     string
		index    Index
		expected string
	}{
		{"empty string", StringIndex(""), "0001"},
		{"string", StringIndex("honu"), "686f6e750001"},
		{"string with nul", StringIndex("a\x00b"), "6100ff620001"},
		{"nil blob", BlobIndex(nil), "0001"},
		{"blob with nul", BlobIndex([]byte{0x00, 0x00}), "00ff00ff0001"},
		{"empty string prefix", StringPrefix(""), ""},
		{"string prefix", StringPrefix("a\x00"), "6100ff"},
		{"blob prefix", BlobPrefix([]byte{0x00, 0x01}), "00ff01"},
		{"ulid", ULIDIndex(ulid.MustParse("7ZZZZZZZZZZZZZZZZZZZZZZZZZ")), "ffffffffffffffffffffffffffffffff"},
		{"uuid", UUIDIndex(uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479")), "f47ac10b58cc4372a5670e02b2c3d479"},
		{"int zero", IntIndex(0), "8000000000000000"},
		{"int negative one", IntIndex(-1), "7fffffffffffffff"},
		{"int min", IntIndex(math.MinInt64), "0000000000000000"},
		{"uint", UIntIndex(300), "000000000000012c"},
		{"false", BoolIndex(false), "00"},
		{"true", BoolIndex(true), "01"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, hex.EncodeToString(tc.index), "the key must have the bytes of the specified encoding")
		})
	}
}

// Checks the keys of floats and the floats that cannot be indexed.
func TestFloatIndex(t *testing.T) {
	tests := []struct {
		name     string
		value    float64
		expected string
		err      error
	}{
		{"zero", 0, "8000000000000000", nil},
		{"negative zero", math.Copysign(0, -1), "8000000000000000", nil},
		{"one", 1, "bff0000000000000", nil},
		{"negative one", -1, "400fffffffffffff", nil},
		{"NaN", math.NaN(), "", ErrInvalidFloat},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			index, err := FloatIndex(tc.value)
			require.ErrorIs(t, err, tc.err, "only NaN cannot be indexed")
			require.Equal(t, tc.expected, hex.EncodeToString(index), "the key must have the bytes of the specified encoding")
		})
	}
}

// Checks the keys of times and the limits of the times that can be indexed.
func TestTimeIndex(t *testing.T) {
	tests := []struct {
		name     string
		value    time.Time
		expected string
		err      error
	}{
		{"epoch", time.Unix(0, 0), "8000000000000000", nil},
		{"time zone", time.Date(1970, time.January, 1, 1, 0, 0, 0, time.FixedZone("CET", 3600)), "8000000000000000", nil},
		{"earliest", time.Unix(0, math.MinInt64), "0000000000000000", nil},
		{"latest", time.Unix(0, math.MaxInt64), "ffffffffffffffff", nil},
		{"zero time", time.Time{}, "", ErrTimeRange},
		{"before range", time.Unix(0, math.MinInt64).Add(-time.Nanosecond), "", ErrTimeRange},
		{"after range", time.Unix(0, math.MaxInt64).Add(time.Nanosecond), "", ErrTimeRange},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			index, err := TimeIndex(tc.value)
			require.ErrorIs(t, err, tc.err, "only times outside of the range cannot be indexed")
			require.Equal(t, tc.expected, hex.EncodeToString(index), "the key must have the bytes of the specified encoding")
		})
	}
}

// Checks that keys are compared by their bytes.
func TestIndexCompare(t *testing.T) {
	tests := []struct {
		name     string
		a        Index
		b        Index
		expected int
	}{
		{"before", StringIndex("a"), StringIndex("ab"), -1},
		{"equal", IntIndex(42), IntIndex(42), 0},
		{"after", IntIndex(1), IntIndex(-1), 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, tc.a.Compare(tc.b), "keys must compare in the order of their bytes")
			require.Equal(t, tc.expected == 0, tc.a.Equal(tc.b), "only keys with the same bytes are equal")
		})
	}
}
