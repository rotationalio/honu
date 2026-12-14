package index

import (
	"fmt"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
)

var (
	ErrCorruptEntry         = errors.New("index entry does not hold an object id")
	ErrFormatValue          = errors.New("only string, []byte, ulid.ULID, uuid.UUID, int64, uint64, float64, time.Time, and bool values can be written as index values")
	ErrInvalidFloat         = errors.New("NaN cannot be indexed")
	ErrMalformedDocument    = errors.New("document cannot be parsed for indexing")
	ErrNoPrefix             = errors.New("prefix lookups are only supported on string and blob fields")
	ErrTimeRange            = errors.New("time cannot be indexed outside of the range of int64 unix nanoseconds")
	ErrUnindexableMIME      = errors.New("only json and msgpack documents can be indexed")
	ErrUniqueViolation      = errors.New("another object already has the value of the unique index")
	ErrUnsupportedFieldType = errors.New("field type cannot be indexed")
	ErrUnsupportedIndexType = errors.New("index type is not supported")
	ErrValueType            = errors.New("value does not match the type of the indexed field")
)

// ValueTypeError reports a value that cannot be indexed as its field type: a Go value
// passed to EncodeKey that does not have the field type's Go type, or a document value
// that cannot be converted to it, such as a string that is not a ULID. It wraps
// ErrValueType, so errors.Is(err, ErrValueType) reports it, and errors.As retrieves the
// field type and the value.
type ValueTypeError struct {
	FieldType metadata.FieldType
	Value     any
}

func (e *ValueTypeError) Error() string {
	return fmt.Sprintf("%s: %T is not a %s value", ErrValueType, e.Value, e.FieldType)
}

func (e *ValueTypeError) Unwrap() error {
	return ErrValueType
}
