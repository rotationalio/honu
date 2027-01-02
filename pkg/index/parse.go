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
// that EncodeIndexKey expects for the field type. The text forms are the ones JSON documents
// use (see Document.IndexKeys), with numbers and booleans as their text:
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

// FormatValue writes a value as the text that ParseValue parses, such as a query
// parameter of an index query. The value must have one of the Go types that EncodeIndexKey
// expects: string, []byte, ulid.ULID, uuid.UUID, int64, uint64, float64, time.Time, or
// bool. ErrFormatValue is returned for any other type, since the text of a value
// depends on the field type that its Go type stands for.
func FormatValue(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case []byte:
		return base64.StdEncoding.EncodeToString(v), nil
	case ulid.ULID:
		return v.String(), nil
	case uuid.UUID:
		return v.String(), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case uint64:
		return strconv.FormatUint(v, 10), nil
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64), nil
	case time.Time:
		return v.Format(time.RFC3339Nano), nil
	case bool:
		return strconv.FormatBool(v), nil
	default:
		return "", errors.Fmt("%w: %T", ErrFormatValue, value)
	}
}
