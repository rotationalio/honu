package metadata_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

func TestRecordIndexKeys(t *testing.T) {
	id := ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9")
	now := time.Date(2026, 12, 21, 12, 0, 0, 5, time.UTC)

	timeIndex, err := keys.TimeIndex(now)
	require.NoError(t, err, "the time must be in range")

	t.Run("values", func(t *testing.T) {
		tests := []struct {
			name      string
			fieldType metadata.FieldType
			value     any
			expected  []keys.Index
		}{
			{"string", metadata.StringField, "honu", []keys.Index{keys.StringIndex("honu")}},
			{"ulid", metadata.ULIDField, id, []keys.Index{keys.ULIDIndex(id)}},
			{"time", metadata.TimeField, now, []keys.Index{timeIndex}},
			{"zero number", metadata.UIntField, uint64(0), []keys.Index{keys.UIntIndex(0)}},
			{"empty string", metadata.StringField, "", []keys.Index{}},
			{"zero ulid", metadata.ULIDField, ulid.Zero, []keys.Index{}},
			{"zero time", metadata.TimeField, time.Time{}, []keys.Index{}},
			{"null of another type", metadata.IntField, "", []keys.Index{}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				indexes, err := metadata.RecordIndexKeys(&metadata.Field{Name: "v", Type: tc.fieldType}, tc.value)
				require.NoError(t, err, "the value must be indexable as the field type")
				require.Equal(t, tc.expected, indexes, "a value has one key and a null value has none")
			})
		}
	})

	t.Run("lists", func(t *testing.T) {
		field := &metadata.Field{Name: "v", Type: metadata.StringField}

		indexes, err := metadata.RecordIndexKeys(field, "b", "", "a", "b")
		require.NoError(t, err, "every value has the type of the field")
		require.Equal(t, []keys.Index{keys.StringIndex("a"), keys.StringIndex("b")}, indexes, "keys are sorted, unique, and skip null values")

		indexes, err = metadata.RecordIndexKeys(field)
		require.NoError(t, err, "a field without values is missing")
		require.Equal(t, []keys.Index{}, indexes, "a missing field has no keys")
	})

	t.Run("errors", func(t *testing.T) {
		tests := []struct {
			name      string
			fieldType metadata.FieldType
			value     any
			err       error
		}{
			{"string as blob", metadata.BlobField, "honu", metadata.ErrValueType},
			{"ulid as string", metadata.StringField, id, metadata.ErrValueType},
			{"time as int", metadata.IntField, now, metadata.ErrValueType},
			{"vector field", metadata.VectorField, "honu", metadata.ErrUnsupportedFieldType},
			{"unknown field type", metadata.UnknownField, "honu", metadata.ErrUnsupportedFieldType},
			{"unsupported value", metadata.IntField, 42, metadata.ErrUnsupportedFieldType},
			{"time out of range", metadata.TimeField, time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC), keys.ErrTimeRange},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				_, err := metadata.RecordIndexKeys(&metadata.Field{Name: "v", Type: tc.fieldType}, tc.value)
				require.ErrorIs(t, err, tc.err, "a value that cannot be indexed must return an error")
			})
		}
	})

	t.Run("value type error", func(t *testing.T) {
		_, err := metadata.RecordIndexKeys(&metadata.Field{Name: "v", Type: metadata.IntField}, "honu")

		var target *metadata.ValueTypeError
		require.ErrorAs(t, err, &target, "the error must expose the field type and the value")
		require.Equal(t, metadata.IntField, target.FieldType, "the error must report the field type")
		require.Equal(t, "honu", target.Value, "the error must report the value")
	})
}
