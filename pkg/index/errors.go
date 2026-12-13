package index

import (
	"fmt"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
)

var (
	ErrInvalidFloat         = errors.New("NaN cannot be indexed")
	ErrNoPrefix             = errors.New("prefix lookups are only supported on string and blob fields")
	ErrTimeRange            = errors.New("time cannot be indexed outside of the range of int64 unix nanoseconds")
	ErrUnsupportedFieldType = errors.New("field type cannot be indexed")
	ErrValueType            = errors.New("value does not have the go type of the indexed field")
)

// ValueTypeError reports a value that does not have the Go type of the field type it
// is indexed as. It wraps ErrValueType, so errors.Is(err, ErrValueType) reports it, and
// errors.As retrieves the field type and the value.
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
