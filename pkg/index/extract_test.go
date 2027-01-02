package index_test

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

const (
	mimeJSON    = "application/json"
	mimeMsgpack = "application/msgpack"
)

var (
	testULID = ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9")
	testUUID = uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479")
	testTime = time.Date(2026, time.December, 13, 9, 30, 15, 250000000, time.UTC)
)

// A document with nested objects and arrays of scalars and objects, in both formats.
const nestedJSON = `{
	"name": "Leatherback",
	"country": "US",
	"tags": ["reptile", "ocean", "reptile"],
	"address": {"country": "MX", "city": null},
	"sightings": [
		{"country": "CR", "count": 3},
		{"country": "US", "count": 1},
		{"count": 2},
		{"country": ["PA", "CO"]}
	],
	"matrix": [[1, 2], [2, 3]],
	"nothing": null
}`

func nestedMsgpack(t *testing.T) []byte {
	data, err := msgp.AppendIntf(nil, map[string]any{
		"name":    "Leatherback",
		"country": "US",
		"tags":    []any{"reptile", "ocean", "reptile"},
		"address": map[string]any{"country": "MX", "city": nil},
		"sightings": []any{
			map[string]any{"country": "CR", "count": 3},
			map[string]any{"country": "US", "count": 1},
			map[string]any{"count": 2},
			map[string]any{"country": []any{"PA", "CO"}},
		},
		"matrix":  []any{[]any{1, 2}, []any{2, 3}},
		"nothing": nil,
	})
	require.NoError(t, err, "the msgpack fixture must encode")
	return data
}

// Checks that dot paths reach nested fields, that arrays at any level contribute one
// key per element, that missing and null fields have no keys, and that keys are sorted
// without duplicates, for both JSON and msgpack documents.
func TestDocumentIndexKeys(t *testing.T) {
	str := func(values ...string) []keys.Index {
		indexes := make([]keys.Index, 0, len(values))
		for _, v := range values {
			indexes = append(indexes, mustKey(t, metadata.StringField, v))
		}
		return indexes
	}

	ints := func(values ...int64) []keys.Index {
		indexes := make([]keys.Index, 0, len(values))
		for _, v := range values {
			indexes = append(indexes, mustKey(t, metadata.IntField, v))
		}
		return indexes
	}

	tests := []struct {
		name  string
		field metadata.Field
		keys  []keys.Index
	}{
		{"top level", metadata.Field{Name: "country", Type: metadata.StringField}, str("US")},
		{"nested", metadata.Field{Name: "address.country", Type: metadata.StringField}, str("MX")},
		{"array of scalars", metadata.Field{Name: "tags", Type: metadata.StringField}, str("ocean", "reptile")},
		{"array of objects", metadata.Field{Name: "sightings.country", Type: metadata.StringField}, str("CO", "CR", "PA", "US")},
		{"array of objects ints", metadata.Field{Name: "sightings.count", Type: metadata.IntField}, ints(1, 2, 3)},
		{"nested arrays", metadata.Field{Name: "matrix", Type: metadata.IntField}, ints(1, 2, 3)},
		{"missing", metadata.Field{Name: "species", Type: metadata.StringField}, []keys.Index{}},
		{"missing nested", metadata.Field{Name: "address.zip", Type: metadata.StringField}, []keys.Index{}},
		{"null", metadata.Field{Name: "nothing", Type: metadata.StringField}, []keys.Index{}},
		{"null nested", metadata.Field{Name: "address.city", Type: metadata.StringField}, []keys.Index{}},
		{"through a scalar", metadata.Field{Name: "name.first", Type: metadata.StringField}, []keys.Index{}},
		{"through an array of scalars", metadata.Field{Name: "tags.first", Type: metadata.StringField}, []keys.Index{}},
	}

	docs := []struct {
		format string
		mime   string
		data   []byte
	}{
		{"json", mimeJSON, []byte(nestedJSON)},
		{"msgpack", mimeMsgpack, nestedMsgpack(t)},
	}

	for _, doc := range docs {
		parsed, err := index.ParseDocument(doc.mime, doc.data)
		require.NoError(t, err, "the %s fixture must parse", doc.format)

		for _, tc := range tests {
			t.Run(doc.format+"/"+tc.name, func(t *testing.T) {
				indexes, err := parsed.IndexKeys(&tc.field)
				require.NoError(t, err, "every value of the field has the field's type")
				require.Equal(t, hexKeys(tc.keys), hexKeys(indexes), "keys must be sorted, unique, and one per value")
			})
		}
	}
}

// Checks how JSON values of each field type are converted: ULIDs, UUIDs, times, and
// bytes are strings, integers must be whole numbers in range, and floats accept any
// number.
func TestDocumentIndexKeysJSONTypes(t *testing.T) {
	// cSpell:ignore AAEC
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		json      string
		value     any
	}{
		{"string", metadata.StringField, `"turtle"`, "turtle"},
		{"blob", metadata.BlobField, `"AAEC/w=="`, []byte{0x00, 0x01, 0x02, 0xff}},
		{"ulid", metadata.ULIDField, `"01JZ8TZ0A1B2C3D4E5F6G7H8J9"`, testULID},
		{"uuid", metadata.UUIDField, `"f47ac10b-58cc-4372-a567-0e02b2c3d479"`, testUUID},
		{"int", metadata.IntField, `-42`, int64(-42)},
		{"int min", metadata.IntField, `-9223372036854775808`, int64(math.MinInt64)},
		{"int max", metadata.IntField, `9223372036854775807`, int64(math.MaxInt64)},
		{"uint", metadata.UIntField, `42`, uint64(42)},
		{"uint max", metadata.UIntField, `18446744073709551615`, uint64(math.MaxUint64)},
		{"float", metadata.FloatField, `1.5`, 1.5},
		{"float from integer", metadata.FloatField, `7`, 7.0},
		{"float exponent", metadata.FloatField, `-2.5e3`, -2500.0},
		{"time", metadata.TimeField, `"2026-12-13T09:30:15.25Z"`, testTime},
		{"time offset", metadata.TimeField, `"2026-12-13T04:30:15.25-05:00"`, testTime},
		{"bool", metadata.BoolField, `true`, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			indexes := docKeys(t, mimeJSON, []byte(`{"v": `+tc.json+`}`), tc.fieldType)
			require.Equal(t, hexKeys([]keys.Index{mustKey(t, tc.fieldType, tc.value)}), hexKeys(indexes), "the JSON value must be indexed as the field type")
		})
	}
}

// Checks how msgpack values of each field type are converted: msgpack's own types are
// used where it has them, with its timestamp extension as TIME and bin as BLOB.
func TestDocumentIndexKeysMsgpackTypes(t *testing.T) {
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		doc       any
		value     any
	}{
		{"string", metadata.StringField, "turtle", "turtle"},
		{"blob", metadata.BlobField, []byte{0x00, 0x01, 0x02, 0xff}, []byte{0x00, 0x01, 0x02, 0xff}},
		{"blob from base64", metadata.BlobField, "AAEC/w==", []byte{0x00, 0x01, 0x02, 0xff}},
		{"ulid", metadata.ULIDField, testULID.String(), testULID},
		{"ulid bytes", metadata.ULIDField, testULID.Bytes(), testULID},
		{"uuid", metadata.UUIDField, testUUID.String(), testUUID},
		{"uuid bytes", metadata.UUIDField, testUUID[:], testUUID},
		{"int", metadata.IntField, int64(-42), int64(-42)},
		{"int from uint", metadata.IntField, uint64(42), int64(42)},
		{"uint", metadata.UIntField, uint64(math.MaxUint64), uint64(math.MaxUint64)},
		{"uint from int", metadata.UIntField, int64(42), uint64(42)},
		{"float64", metadata.FloatField, 1.5, 1.5},
		{"float32", metadata.FloatField, float32(1.5), 1.5},
		{"float from int", metadata.FloatField, int64(-7), -7.0},
		{"float from uint", metadata.FloatField, uint64(7), 7.0},
		{"time", metadata.TimeField, testTime, testTime},
		{"time string", metadata.TimeField, "2026-12-13T09:30:15.25Z", testTime},
		{"bool", metadata.BoolField, false, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := msgp.AppendIntf(nil, map[string]any{"v": tc.doc})
			require.NoError(t, err, "the msgpack fixture must encode")

			indexes := docKeys(t, mimeMsgpack, data, tc.fieldType)
			require.Equal(t, hexKeys([]keys.Index{mustKey(t, tc.fieldType, tc.value)}), hexKeys(indexes), "the msgpack value must be indexed as the field type")
		})
	}
}

// Checks that msgpack's standard timestamp extension (-1) is indexed as TIME, as well
// as the msgp library's own time extension that AppendIntf writes.
func TestDocumentIndexKeysMsgpackTimestamp(t *testing.T) {
	// {"v": timestamp 96}: ext 8 of type -1 holding uint32 nanoseconds and int64 seconds.
	data := []byte{0x81, 0xa1, 'v', 0xc7, 0x0c, 0xff}
	data = binary.BigEndian.AppendUint32(data, uint32(testTime.Nanosecond()))
	data = binary.BigEndian.AppendUint64(data, uint64(testTime.Unix()))

	indexes := docKeys(t, mimeMsgpack, data, metadata.TimeField)
	require.Equal(t, hexKeys([]keys.Index{mustKey(t, metadata.TimeField, testTime)}), hexKeys(indexes), "the standard timestamp extension must be indexed as TIME")
}

// Checks that values that cannot be converted to the field type return a ValueTypeError
// that names the field type, rather than being skipped.
func TestDocumentIndexKeysValueType(t *testing.T) {
	tests := []struct {
		name      string
		fieldType metadata.FieldType
		json      string
	}{
		{"string from number", metadata.StringField, `42`},
		{"string from object", metadata.StringField, `{"a": "b"}`},
		{"blob not base64", metadata.BlobField, `"not base64!"`},
		{"blob from number", metadata.BlobField, `1`},
		{"ulid not canonical", metadata.ULIDField, `"turtle"`},
		{"ulid from number", metadata.ULIDField, `1`},
		{"uuid not canonical", metadata.UUIDField, `"turtle"`},
		{"int fraction", metadata.IntField, `1.5`},
		{"int exponent", metadata.IntField, `1e3`},
		{"int overflow", metadata.IntField, `9223372036854775808`},
		{"int from string", metadata.IntField, `"42"`},
		{"uint negative", metadata.UIntField, `-1`},
		{"uint overflow", metadata.UIntField, `18446744073709551616`},
		{"uint fraction", metadata.UIntField, `1.5`},
		{"float from string", metadata.FloatField, `"1.5"`},
		{"float from bool", metadata.FloatField, `true`},
		{"time not rfc 3339", metadata.TimeField, `"December 13, 2026"`},
		{"time from number", metadata.TimeField, `1797154215`},
		{"bool from string", metadata.BoolField, `"true"`},
		{"bool from number", metadata.BoolField, `1`},
		{"one bad element", metadata.StringField, `["a", 1, "b"]`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := index.ParseDocument(mimeJSON, []byte(`{"v": `+tc.json+`}`))
			require.NoError(t, err, "the document is valid JSON")

			_, err = doc.IndexKeys(&metadata.Field{Name: "v", Type: tc.fieldType})
			require.ErrorIs(t, err, index.ErrValueType, "a value of the wrong type must be rejected")

			var target *index.ValueTypeError
			require.True(t, errors.As(err, &target), "the error must be a ValueTypeError")
			require.Equal(t, tc.fieldType, target.FieldType, "the error must name the field type")
		})
	}

	t.Run("msgpack", func(t *testing.T) {
		tests := []struct {
			name      string
			fieldType metadata.FieldType
			doc       any
		}{
			{"int overflow", metadata.IntField, uint64(math.MaxInt64) + 1},
			{"uint negative", metadata.UIntField, int64(-1)},
			{"ulid short bytes", metadata.ULIDField, []byte{0x01, 0x02}},
			{"uuid short bytes", metadata.UUIDField, []byte{0x01, 0x02}},
			{"string from bytes", metadata.StringField, []byte("turtle")},
			{"time from int", metadata.TimeField, int64(1797154215)},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				data, err := msgp.AppendIntf(nil, map[string]any{"v": tc.doc})
				require.NoError(t, err, "the msgpack fixture must encode")

				doc, err := index.ParseDocument(mimeMsgpack, data)
				require.NoError(t, err, "the document is valid msgpack")

				_, err = doc.IndexKeys(&metadata.Field{Name: "v", Type: tc.fieldType})
				require.ErrorIs(t, err, index.ErrValueType, "a value of the wrong type must be rejected")
			})
		}
	})
}

// Checks that fields of types that cannot be indexed are rejected even when the
// document does not have the field, and that encoding errors are returned.
func TestDocumentIndexKeysErrors(t *testing.T) {
	doc, err := index.ParseDocument(mimeJSON, []byte(`{"v": 1, "nan": "NaN", "t": "0001-01-01T00:00:00Z"}`))
	require.NoError(t, err, "the document is valid JSON")

	for _, ft := range []metadata.FieldType{metadata.UnknownField, metadata.VectorField, metadata.FieldType(42)} {
		_, err = doc.IndexKeys(&metadata.Field{Name: "v", Type: ft})
		require.ErrorIs(t, err, index.ErrUnsupportedFieldType, "%s fields cannot be indexed", ft)
	}

	_, err = doc.IndexKeys(&metadata.Field{Name: "t", Type: metadata.TimeField})
	require.ErrorIs(t, err, index.ErrTimeRange, "times that EncodeIndexKey rejects must be rejected")
}

// Checks which media types and data can be parsed for indexing.
func TestParseDocument(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		for _, mt := range []string{mimeJSON, mimeMsgpack} {
			doc, err := index.ParseDocument(mt, nil)
			require.NoError(t, err, "an empty %s document is valid", mt)

			indexes, err := doc.IndexKeys(&metadata.Field{Name: "v", Type: metadata.StringField})
			require.NoError(t, err, "an empty document has no values to reject")
			require.Empty(t, indexes, "an empty document has no fields")
		}
	})

	t.Run("scalar root", func(t *testing.T) {
		doc, err := index.ParseDocument(mimeJSON, []byte(`"turtle"`))
		require.NoError(t, err, "a JSON scalar is a valid document")

		indexes, err := doc.IndexKeys(&metadata.Field{Name: "v", Type: metadata.StringField})
		require.NoError(t, err, "a scalar document has no fields to reject")
		require.Empty(t, indexes, "a scalar document has no fields")
	})

	t.Run("media type parameters", func(t *testing.T) {
		_, err := index.ParseDocument("application/json; charset=utf-8", []byte(`{}`))
		require.NoError(t, err, "parameters of the media type must be ignored")
	})

	unindexable := []string{"", "text/plain", "application/octet-stream", "not a mime type"}
	for _, mt := range unindexable {
		t.Run("unindexable "+mt, func(t *testing.T) {
			_, err := index.ParseDocument(mt, []byte(`{}`))
			require.ErrorIs(t, err, index.ErrUnindexableMIME, "only JSON and msgpack can be indexed")
		})
	}

	malformed := []struct {
		name string
		mime string
		data []byte
	}{
		{"json syntax", mimeJSON, []byte(`{"v": `)},
		{"json trailing value", mimeJSON, []byte(`{"v": 1} {"v": 2}`)},
		{"json trailing garbage", mimeJSON, []byte(`{"v": 1} x`)},
		{"msgpack truncated", mimeMsgpack, []byte{0x81, 0xa1, 'v'}},
		{"msgpack trailing", mimeMsgpack, []byte{0x81, 0xa1, 'v', 0x01, 0x01}},
		{"msgpack non-string key", mimeMsgpack, []byte{0x81, 0x01, 0x01}},
	}
	for _, tc := range malformed {
		t.Run("malformed "+tc.name, func(t *testing.T) {
			_, err := index.ParseDocument(tc.mime, tc.data)
			require.ErrorIs(t, err, index.ErrMalformedDocument, "a document that is not one valid value must be rejected")
		})
	}

	t.Run("json trailing whitespace", func(t *testing.T) {
		_, err := index.ParseDocument(mimeJSON, []byte("{\"v\": 1}\n\t "))
		require.NoError(t, err, "whitespace after the JSON value is allowed")
	})
}

func docKeys(t *testing.T, mediaType string, data []byte, fieldType metadata.FieldType) []keys.Index {
	t.Helper()
	doc, err := index.ParseDocument(mediaType, data)
	require.NoError(t, err, "the fixture must parse")

	indexes, err := doc.IndexKeys(&metadata.Field{Name: "v", Type: fieldType})
	require.NoError(t, err, "the value must convert to the field type")
	return indexes
}

func mustKey(t *testing.T, fieldType metadata.FieldType, value any) keys.Index {
	t.Helper()
	key, err := index.EncodeIndexKey(fieldType, value)
	require.NoError(t, err, "the expected key must encode")
	return key
}

func hexKeys(indexes []keys.Index) []string {
	out := make([]string, 0, len(indexes))
	for _, key := range indexes {
		out = append(out, hex.EncodeToString(key))
	}
	return out
}
