package index

import (
	"encoding/base64"
	"strconv"
	"time"
	"uuid"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/ulid"
)

// ParseValue parses the text of a value, such as a query parameter, into the Go type
// that EncodeKey expects for the field type. The text forms are the ones JSON documents
// use (see Document.Keys), with numbers and booleans as their text:
//
//   - STRING: the text as it is
//   - BLOB: standard base64
//   - ULID, UUID: the canonical string
//   - INT, UINT, FLOAT: a decimal number
//   - TIME: an RFC 3339 time
//   - BOOL: true or false (see strconv.ParseBool)
//
// A ValueTypeError is returned if the text cannot be parsed as the field type, and
// ErrUnsupportedFieldType for fields that cannot be indexed.
func ParseValue(fieldType metadata.FieldType, text string) (value any, err error) {
	switch fieldType {
	case metadata.StringField:
		return text, nil
	case metadata.BlobField:
		value, err = base64.StdEncoding.DecodeString(text)
	case metadata.ULIDField:
		value, err = ulid.Parse(text)
	case metadata.UUIDField:
		value, err = uuid.Parse(text)
	case metadata.IntField:
		value, err = strconv.ParseInt(text, 10, 64)
	case metadata.UIntField:
		value, err = strconv.ParseUint(text, 10, 64)
	case metadata.FloatField:
		value, err = strconv.ParseFloat(text, 64)
	case metadata.TimeField:
		value, err = time.Parse(time.RFC3339Nano, text)
	case metadata.BoolField:
		value, err = strconv.ParseBool(text)
	default:
		return nil, errors.Fmt("%w: %s", ErrUnsupportedFieldType, fieldType)
	}

	if err != nil {
		return nil, errValueType(fieldType, text)
	}
	return value, nil
}
