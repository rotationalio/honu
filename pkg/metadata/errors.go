package metadata

import (
	"fmt"

	"go.rtnl.ai/honu/pkg/errors"
)

var (
	ErrUnknownCompressionAlgorithm = errors.New("unknown compression algorithm")
	ErrUnknownEncryptionAlgorithm  = errors.New("unknown encryption algorithm")
	ErrUnknownFieldType            = errors.New("unknown field type")
	ErrUnknownIndexType            = errors.New("unknown index type")
	ErrUnsupportedFieldType        = errors.New("field type cannot be indexed")
	ErrValueType                   = errors.New("value does not match the type of the indexed field")
)

// ValueTypeError reports a value that cannot be indexed as its field type: a Go value
// that does not have the field type's Go type, or a document value that cannot be
// converted to it, such as a string that is not a ULID. It wraps ErrValueType, so
// errors.Is(err, ErrValueType) reports it, and errors.As retrieves the field type and
// the value.
type ValueTypeError struct {
	FieldType FieldType
	Value     any
}

func (e *ValueTypeError) Error() string {
	return fmt.Sprintf("%s: %T is not a %s value", ErrValueType, e.Value, e.FieldType)
}

func (e *ValueTypeError) Unwrap() error {
	return ErrValueType
}
