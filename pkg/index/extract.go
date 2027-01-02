package index

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

// Document is anything that the index keys of its fields can be computed from, such as
// a parsed JSON or msgpack document (see ParseDocument).
type Document interface {
	// IndexKeys returns the index keys of the field's values in the document, sorted
	// and without duplicates (see EncodeIndexKey). The field's name is a path of keys
	// separated by dots, such as "address.country". An array anywhere along the path
	// contributes one value for each of its elements, so a field of an array of objects
	// is indexed for every object. A document that does not have the field, or whose
	// field is null, has no keys.
	//
	// A ValueTypeError is returned if a value of the field cannot be converted to the
	// field's type. ErrUnsupportedFieldType is returned for fields that cannot be
	// indexed.
	IndexKeys(field *metadata.Field) (indexes []keys.Index, err error)
}

// A parsed msgpack or JSON document.
type parsedDocument struct {
	root any
}

var _ Document = (*parsedDocument)(nil)

// ParseDocument parses a document of the media type so that its fields can be indexed.
// Parse a document once and compute the keys of every index from it.
// Only JSON and msgpack documents can be indexed: ErrUnindexableMIME is returned for
// any other media type, and ErrMalformedDocument if the data is not one valid value
// of its media type. An empty document is valid and has no fields.
func ParseDocument(mediaType string, data []byte) (_ Document, err error) {
	var format mime.MIME
	if format, err = mime.Parse(mediaType); err != nil || (format != mime.JSON && format != mime.MSGPACK) {
		return nil, errors.Fmt("%w: %q", ErrUnindexableMIME, mediaType)
	}

	doc := &parsedDocument{}
	if len(data) == 0 {
		return doc, nil
	}

	switch format {
	case mime.JSON:
		// Numbers are kept as json.Number so that integers are not rounded to floats.
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err = decoder.Decode(&doc.root); err != nil {
			return nil, errors.Fmt("%w: %w", ErrMalformedDocument, err)
		}

		if _, err = decoder.Token(); err != io.EOF {
			return nil, errors.Fmt("%w: data follows the JSON value", ErrMalformedDocument)
		}

	case mime.MSGPACK:
		var rest []byte
		if doc.root, rest, err = msgp.ReadIntfBytes(data); err != nil {
			return nil, errors.Fmt("%w: %w", ErrMalformedDocument, err)
		}

		if len(rest) > 0 {
			return nil, errors.Fmt("%w: data follows the msgpack value", ErrMalformedDocument)
		}
	}
	return doc, nil
}

// IndexKeys implements Document.
func (d *parsedDocument) IndexKeys(field *metadata.Field) (indexes []keys.Index, err error) {
	var values []any
	collect(d.root, strings.Split(field.Name, "."), &values)

	indexes = make([]keys.Index, 0, len(values))
	for _, value := range values {
		if value, err = convert(field.Type, value); err != nil {
			return nil, err
		}

		var key keys.Index
		if key, err = EncodeIndexKey(field.Type, value); err != nil {
			return nil, err
		}
		indexes = append(indexes, key)
	}

	slices.SortFunc(indexes, keys.Index.Compare)
	return slices.CompactFunc(indexes, keys.Index.Equal), nil
}

// Appends the values at the path below v to values. Arrays are flattened at every level,
// and a path that does not exist, or that passes through a value that is not an object,
// contributes no values.
func collect(v any, path []string, values *[]any) {
	if array, ok := v.([]any); ok {
		for _, elem := range array {
			collect(elem, path, values)
		}
		return
	}

	if len(path) == 0 {
		if v != nil {
			*values = append(*values, v)
		}
		return
	}

	if object, ok := v.(map[string]any); ok {
		if child, ok := object[path[0]]; ok {
			collect(child, path[1:], values)
		}
	}
}

// Converts a value parsed from a JSON or msgpack document to the Go type that EncodeIndexKey
// expects for the field type. JSON has no types for ULIDs, UUIDs, times, or bytes, so
// they are strings: canonical ULIDs and UUIDs, RFC 3339 times, and base64 bytes.
// Integers must be whole numbers that fit the field type, while floats accept any
// number.
func convert(fieldType metadata.FieldType, value any) (any, error) {
	switch fieldType {
	case metadata.StringField:
		if s, ok := value.(string); ok {
			return s, nil
		}

	case metadata.BlobField:
		switch v := value.(type) {
		case []byte:
			return v, nil
		case string:
			if b, err := base64.StdEncoding.DecodeString(v); err == nil {
				return b, nil
			}
		}

	case metadata.ULIDField:
		switch v := value.(type) {
		case string:
			if u, err := ulid.Parse(v); err == nil {
				return u, nil
			}
		case []byte:
			if len(v) == 16 {
				return ulid.ULID(v), nil
			}
		}

	case metadata.UUIDField:
		switch v := value.(type) {
		case string:
			if u, err := uuid.Parse(v); err == nil {
				return u, nil
			}
		case []byte:
			if len(v) == 16 {
				return uuid.UUID(v), nil
			}
		}

	case metadata.IntField:
		switch v := value.(type) {
		case int64:
			return v, nil
		case uint64:
			if v <= math.MaxInt64 {
				return int64(v), nil
			}
		case json.Number:
			if n, err := v.Int64(); err == nil {
				return n, nil
			}
		}

	case metadata.UIntField:
		switch v := value.(type) {
		case uint64:
			return v, nil
		case int64:
			if v >= 0 {
				return uint64(v), nil
			}
		case json.Number:
			if n, err := parseUint(v); err == nil {
				return n, nil
			}
		}

	case metadata.FloatField:
		switch v := value.(type) {
		case float64:
			return v, nil
		case float32:
			return float64(v), nil
		case int64:
			return float64(v), nil
		case uint64:
			return float64(v), nil
		case json.Number:
			if f, err := v.Float64(); err == nil {
				return f, nil
			}
		}

	case metadata.TimeField:
		switch v := value.(type) {
		case time.Time:
			return v, nil
		case string:
			if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
				return t, nil
			}
		}

	case metadata.BoolField:
		if b, ok := value.(bool); ok {
			return b, nil
		}

	default:
		return nil, errors.Fmt("%w: %s", ErrUnsupportedFieldType, fieldType)
	}

	return nil, errValueType(fieldType, value)
}

// Parses a JSON number as a uint64, which json.Number has no method for.
func parseUint(n json.Number) (uint64, error) {
	var u uint64
	err := json.Unmarshal([]byte(n), &u)
	return u, err
}
