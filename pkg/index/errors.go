package index

import (
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
)

var (
	ErrCorruptEntry         = errors.New("index entry does not hold an object id")
	ErrFormatValue          = errors.New("only string, []byte, ulid.ULID, uuid.UUID, int64, uint64, float64, time.Time, and bool values can be written as index values")
	ErrInvalidFloat         = keys.ErrInvalidFloat
	ErrMalformedDocument    = errors.New("document cannot be parsed for indexing")
	ErrNoPrefix             = errors.New("prefix lookups are only supported on string and blob fields")
	ErrTimeRange            = keys.ErrTimeRange
	ErrUnindexableMIME      = errors.New("only json and msgpack documents can be indexed")
	ErrUniqueViolation      = errors.New("another object already has the value of the unique index")
	ErrUnsupportedFieldType = metadata.ErrUnsupportedFieldType
	ErrUnsupportedIndexType = errors.New("index type is not supported")
	ErrValueType            = metadata.ErrValueType
)

// ValueTypeError reports a value that cannot be indexed as its field type. It is
// defined in the metadata package so that system records can return it too.
type ValueTypeError = metadata.ValueTypeError
