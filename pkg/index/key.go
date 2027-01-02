package index

import (
	"time"
	"uuid"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

// EncodeIndexKey returns the index key of a value of the field type (see keys.Index).
// The value must have the Go type of the field type:
//
//   - STRING: string
//   - BLOB: []byte
//   - ULID: ulid.ULID
//   - UUID: uuid.UUID
//   - INT: int64
//   - UINT: uint64
//   - FLOAT: float64, which must not be NaN
//   - TIME: time.Time, between 1677-09-21 and 2262-04-11
//   - BOOL: bool
//
// ErrUnsupportedFieldType is returned for VECTOR fields and unknown types, and
// ErrValueType if the value does not have the Go type of the field type.
func EncodeIndexKey(fieldType metadata.FieldType, value any) (_ keys.Index, err error) {
	switch fieldType {
	case metadata.StringField:
		s, ok := value.(string)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.StringIndex(s), nil

	case metadata.BlobField:
		b, ok := value.([]byte)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.BlobIndex(b), nil

	case metadata.ULIDField:
		u, ok := value.(ulid.ULID)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.ULIDIndex(u), nil

	case metadata.UUIDField:
		u, ok := value.(uuid.UUID)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.UUIDIndex(u), nil

	case metadata.IntField:
		n, ok := value.(int64)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.IntIndex(n), nil

	case metadata.UIntField:
		n, ok := value.(uint64)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.UIntIndex(n), nil

	case metadata.FloatField:
		f, ok := value.(float64)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.FloatIndex(f)

	case metadata.TimeField:
		t, ok := value.(time.Time)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.TimeIndex(t)

	case metadata.BoolField:
		b, ok := value.(bool)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.BoolIndex(b), nil

	default:
		return nil, errors.Fmt("%w: %s", ErrUnsupportedFieldType, fieldType)
	}
}

// EncodePrefix returns the start of the index key of every string or blob that begins
// with the value: the key of the value without its terminator. ErrNoPrefix is returned
// for the other field types, whose keys have a fixed length.
func EncodePrefix(fieldType metadata.FieldType, value any) (keys.Index, error) {
	switch fieldType {
	case metadata.StringField:
		s, ok := value.(string)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.StringPrefix(s), nil

	case metadata.BlobField:
		b, ok := value.([]byte)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return keys.BlobPrefix(b), nil

	default:
		return nil, ErrNoPrefix
	}
}

func errValueType(fieldType metadata.FieldType, value any) error {
	return &ValueTypeError{FieldType: fieldType, Value: value}
}
