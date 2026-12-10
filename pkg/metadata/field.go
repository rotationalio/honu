package metadata

import (
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/ulid"
)

type Field struct {
	Name       string    `json:"name" msg:"name"`
	Type       FieldType `json:"type" msg:"type"`
	Collection ulid.ULID `json:"collection" msg:"collection"`
}

type FieldType uint8

const (
	StringField FieldType = iota
	BlobField
	ULIDField
	UUIDField
	IntField
	UIntField
	FloatField
	TimeField
	VectorField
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

var fieldTypeNames = [9]string{
	"STRING", "BLOB", "ULID", "UUID", "INT",
	"UINT", "FLOAT", "TIME", "VECTOR",
}

func ParseFieldType(s string) (FieldType, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	for i, name := range fieldTypeNames {
		if s == name {
			return FieldType(i), nil
		}
	}
	return FieldType(0), fmt.Errorf("unknown field type: %q", s)
}

func (t FieldType) String() string {
	if int(t) < len(fieldTypeNames) {
		return fieldTypeNames[t]
	}
	return ""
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
