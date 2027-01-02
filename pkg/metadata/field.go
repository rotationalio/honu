package metadata

import (
	"encoding"
	"encoding/json"
	"io"
	"strings"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/ulid"
)

//go:generate msgp
//msgp:replace ulid.ULID with:[16]byte

// Field identifies a field of the documents in a collection: the field that an index
// is computed from, or the field of another collection that a foreign key refers to.
type Field struct {
	// Name is the path of the field in the document; nested fields are separated by
	// dots, e.g. "address.country".
	Name string `json:"name" msg:"name"`

	// Type is the type that the field's values are indexed as.
	Type FieldType `json:"type" msg:"type"`

	// Collection is the ID of the collection that holds the field. It is only set for
	// the Ref of a foreign key; zero means the collection of the index.
	Collection ulid.ULID `json:"collection" msg:"collection"`
}

// FieldType is the type that the values of an indexed field are converted to and
// compared as. The zero value is UnknownField, so a field whose type was never set
// cannot be indexed by mistake.
type FieldType uint8

const (
	UnknownField FieldType = iota // The type has not been set; it cannot be indexed
	StringField                   // UTF-8 strings, compared byte by byte
	BlobField                     // Raw bytes, compared byte by byte
	ULIDField                     // ULIDs, compared as their 16 bytes
	UUIDField                     // UUIDs, compared as their 16 bytes
	IntField                      // Signed 64-bit integers
	UIntField                     // Unsigned 64-bit integers
	FloatField                    // 64-bit floating point numbers; NaN cannot be indexed
	TimeField                     // Timestamps with nanosecond precision, compared as instants
	BoolField                     // Booleans; false sorts before true
	VectorField                   // Embedding vectors for VECTOR indexes; not supported in v1
)

var (
	_ lani.Encodable             = (*Field)(nil)
	_ lani.Decodable             = (*Field)(nil)
	_ encoding.BinaryMarshaler   = (*Field)(nil)
	_ encoding.BinaryUnmarshaler = (*Field)(nil)
	_ io.WriterTo                = (*Field)(nil)
	_ io.ReaderFrom              = (*Field)(nil)
)

func (o *Field) Size() int {
	// Name, Type (uint8), and Collection (ULID)
	return sizeBytes(len(o.Name)) + 1 + 16
}

func (o *Field) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeString(o.Name); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(uint8(o.Type)); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(o.Collection); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (o *Field) Decode(d *lani.Decoder) (err error) {
	if o.Name, err = d.DecodeString(); err != nil {
		return err
	}

	var t uint8
	if t, err = d.DecodeUint8(); err != nil {
		return err
	}
	o.Type = FieldType(t)

	if o.Collection, err = d.DecodeULID(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *Field) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *Field) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *Field) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *Field) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}

// Returns true if the field has a name of non-empty keys separated by dots and a type
// that index keys are defined for (see index.EncodeIndexKey).
func (o *Field) indexable() bool {
	if o == nil || o.Name == "" {
		return false
	}

	for part := range strings.SplitSeq(o.Name, ".") {
		if part == "" {
			return false
		}
	}

	return o.Type.indexable()
}

// Returns true if index keys are defined for values of the field type.
func (t FieldType) indexable() bool {
	switch t {
	case StringField, BlobField, ULIDField, UUIDField, IntField, UIntField, FloatField, TimeField, BoolField:
		return true
	default:
		return false
	}
}

var fieldTypeNames = [11]string{
	"UNKNOWN", "STRING", "BLOB", "ULID", "UUID", "INT",
	"UINT", "FLOAT", "TIME", "BOOL", "VECTOR",
}

// ParseFieldType parses the name of a field type, ignoring case and surrounding space.
// ErrUnknownFieldType is returned if the name is not a field type.
func ParseFieldType(s string) (FieldType, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	for i, name := range fieldTypeNames {
		if s == name {
			return FieldType(i), nil
		}
	}
	return UnknownField, errors.Fmt("%w: %q", ErrUnknownFieldType, s)
}

// String returns the name of the field type, or UNKNOWN if it is not a field type.
func (t FieldType) String() string {
	if int(t) < len(fieldTypeNames) {
		return fieldTypeNames[t]
	}
	return fieldTypeNames[UnknownField]
}

func (t FieldType) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.String())
}

func (t *FieldType) UnmarshalJSON(data []byte) (err error) {
	var alg string
	if err := json.Unmarshal(data, &alg); err != nil {
		return err
	}
	if *t, err = ParseFieldType(alg); err != nil {
		return err
	}
	return nil
}

func (t FieldType) Value() uint8 {
	return uint8(t)
}
