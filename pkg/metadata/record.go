package metadata

import (
	"slices"
	"time"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

// RecordIndexKeys returns the index keys of one field of a system record, sorted and
// without duplicates. The values are those of the field, each with a fixed Go type:
// string, ulid.ULID, uint64, or time.Time. A field that holds a list passes a value for
// each element. A null value has no key, which is an empty string, a zero ULID, or a
// zero time; zero is a number like any other. A field that the record does not have has
// no values and so no keys.
//
// Values are not converted, so a ValueTypeError is returned if the field type is not
// the type of a value, and ErrUnsupportedFieldType if the field type cannot be indexed
// at all.
func RecordIndexKeys(field *Field, values ...any) (indexes []keys.Index, err error) {
	indexes = make([]keys.Index, 0, len(values))
	for _, value := range values {
		var index keys.Index
		if index, err = recordIndex(field.Type, value); err != nil {
			return nil, err
		}

		if index != nil {
			indexes = append(indexes, index)
		}
	}

	slices.SortFunc(indexes, keys.Index.Compare)
	return slices.CompactFunc(indexes, keys.Index.Equal), nil
}

// Returns the index key of a value of a system record as the field type, or nil if the
// value is null (see RecordIndexKeys).
func recordIndex(fieldType FieldType, value any) (index keys.Index, err error) {
	var valueType FieldType

	switch v := value.(type) {
	case string:
		if v == "" {
			return nil, nil
		}
		valueType, index = StringField, keys.StringIndex(v)

	case ulid.ULID:
		if v.IsZero() {
			return nil, nil
		}
		valueType, index = ULIDField, keys.ULIDIndex(v)

	case uint64:
		valueType, index = UIntField, keys.UIntIndex(v)

	case time.Time:
		if v.IsZero() {
			return nil, nil
		}

		valueType = TimeField
		if index, err = keys.TimeIndex(v); err != nil {
			return nil, err
		}

	default:
		return nil, errors.Fmt("%w: %T", ErrUnsupportedFieldType, value)
	}

	if fieldType != valueType {
		if !fieldType.indexable() {
			return nil, errors.Fmt("%w: %s", ErrUnsupportedFieldType, fieldType)
		}
		return nil, &ValueTypeError{FieldType: fieldType, Value: value}
	}
	return index, nil
}
