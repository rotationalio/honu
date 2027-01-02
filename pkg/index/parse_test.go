package index_test

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
)

// Checks that the text of each field type parses to the Go type that EncodeIndexKey
// expects, so that a parsed value finds the same key as the document value.
func TestParseValue(t *testing.T) {
	// cSpell:ignore AAEC
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		text      string
		value     any
	}{
		{"string", metadata.StringField, "turtle", "turtle"},
		{"empty string", metadata.StringField, "", ""},
		{"blob", metadata.BlobField, "AAEC/w==", []byte{0x00, 0x01, 0x02, 0xff}},
		{"ulid", metadata.ULIDField, "01JZ8TZ0A1B2C3D4E5F6G7H8J9", testULID},
		{"uuid", metadata.UUIDField, "f47ac10b-58cc-4372-a567-0e02b2c3d479", testUUID},
		{"int", metadata.IntField, "-42", int64(-42)},
		{"int min", metadata.IntField, "-9223372036854775808", int64(math.MinInt64)},
		{"uint max", metadata.UIntField, "18446744073709551615", uint64(math.MaxUint64)},
		{"float", metadata.FloatField, "-2.5e3", -2500.0},
		{"float integer", metadata.FloatField, "7", 7.0},
		{"time", metadata.TimeField, "2026-12-13T09:30:15.25Z", testTime},
		{"time offset", metadata.TimeField, "2026-12-13T04:30:15.25-05:00", testTime},
		{"bool", metadata.BoolField, "true", true},
		{"bool short", metadata.BoolField, "0", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			value, err := index.ParseValue(tc.fieldType, tc.text)
			require.NoError(t, err, "the text must parse as the field type")
			require.Equal(t, hexKeys([]keys.Index{mustKey(t, tc.fieldType, tc.value)}), hexKeys([]keys.Index{mustKey(t, tc.fieldType, value)}), "the parsed value must have the key of the expected value")
		})
	}
}

// Checks that text that cannot be parsed as the field type is a ValueTypeError, and
// that fields that cannot be indexed are rejected.
func TestParseValueErrors(t *testing.T) {
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		text      string
		err       error
	}{
		{"blob not base64", metadata.BlobField, "not base64!", index.ErrValueType},
		{"ulid", metadata.ULIDField, "turtle", index.ErrValueType},
		{"uuid", metadata.UUIDField, "turtle", index.ErrValueType},
		{"int fraction", metadata.IntField, "1.5", index.ErrValueType},
		{"int overflow", metadata.IntField, "9223372036854775808", index.ErrValueType},
		{"uint negative", metadata.UIntField, "-1", index.ErrValueType},
		{"float", metadata.FloatField, "one", index.ErrValueType},
		{"time", metadata.TimeField, "December 13, 2026", index.ErrValueType},
		{"bool", metadata.BoolField, "yes", index.ErrValueType},
		{"unknown", metadata.UnknownField, "x", index.ErrUnsupportedFieldType},
		{"vector", metadata.VectorField, "x", index.ErrUnsupportedFieldType},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := index.ParseValue(tc.fieldType, tc.text)
			require.ErrorIs(t, err, tc.err, "the text must be rejected")
		})
	}
}

// Checks that each Go value is written as the text that ParseValue parses back to the
// same key, so that a client query finds the objects the server indexed.
func TestFormatValue(t *testing.T) {
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		value     any
		text      string
	}{
		{"string", metadata.StringField, "green turtle", "green turtle"},
		{"empty string", metadata.StringField, "", ""},
		{"blob", metadata.BlobField, []byte{0x00, 0x01, 0x02, 0xff}, "AAEC/w=="},
		{"ulid", metadata.ULIDField, testULID, "01JZ8TZ0A1B2C3D4E5F6G7H8J9"},
		{"uuid", metadata.UUIDField, testUUID, "f47ac10b-58cc-4372-a567-0e02b2c3d479"},
		{"int", metadata.IntField, int64(math.MinInt64), "-9223372036854775808"},
		{"uint", metadata.UIntField, uint64(math.MaxUint64), "18446744073709551615"},
		{"float", metadata.FloatField, -2500.125, "-2500.125"},
		{"float small", metadata.FloatField, 1e-300, "1e-300"},
		{"time", metadata.TimeField, testTime, "2026-12-13T09:30:15.25Z"},
		{"time offset", metadata.TimeField, testTime.In(time.FixedZone("EST", -5*3600)), "2026-12-13T04:30:15.25-05:00"},
		{"bool", metadata.BoolField, true, "true"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text, err := index.FormatValue(tc.value)
			require.NoError(t, err, "the value must be formatted")
			require.Equal(t, tc.text, text, "the value must be written in the text form of its field type")

			parsed, err := index.ParseValue(tc.fieldType, text)
			require.NoError(t, err, "the formatted text must parse as the field type")
			require.Equal(t, hexKeys([]keys.Index{mustKey(t, tc.fieldType, tc.value)}), hexKeys([]keys.Index{mustKey(t, tc.fieldType, parsed)}), "the parsed text must have the key of the value")
		})
	}
}

// Checks that values whose Go type is not one that EncodeIndexKey expects are rejected
// rather than written in a form that the server may parse differently.
func TestFormatValueErrors(t *testing.T) {
	for _, value := range []any{nil, 42, int32(42), float32(1.5), struct{}{}, &testULID} {
		_, err := index.FormatValue(value)
		require.ErrorIs(t, err, index.ErrFormatValue, "a %T value must be rejected", value)
	}
}
