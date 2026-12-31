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

// IndexList is a list of indexes.
type IndexList []*Index

// IsZero reports whether the list is empty. msgp calls it for fields tagged omitzero,
// so that an empty list is omitted, as it is in JSON.
func (i IndexList) IsZero() bool {
	return len(i) == 0
}

// Indexes are nested btree buckets inside of collections that allow for efficient
// lookups of objects based on specific attributes and aid in querying and retrieval.
// Index metadata defines how the index is structured and what it contains.
//
// The server computes the entries of an index from the documents it stores, in the same
// transaction as each write, so clients never supply index values. Every index is
// sparse: a document that does not have the field has no entry, and a field whose value
// is an array has one entry for each element. Index entries are not replicated; each
// replica builds them from the documents that it holds.
type Index struct {
	// ID names the bucket that holds the index entries in the collection.
	ID ulid.ULID `json:"id" msg:"id"`

	// Name identifies the index in its collection.
	Name string `json:"name" msg:"name"`

	// Type determines how the index maps values to objects.
	Type IndexType `json:"type" msg:"type"`

	// Field is the field of the documents that the index is computed from.
	Field *Field `json:"field" msg:"field"`

	// Ref is the field in another collection that a FOREIGN_KEY index refers to; it is
	// nil for the other index types.
	Ref *Field `json:"ref" msg:"ref"`
}

// IndexType determines how an index maps the values of a field to objects. Only UNIQUE
// and INDEX are supported in v1; the other types are reserved for future versions.
type IndexType uint8

const (
	IndexTypeUnknown IndexType = iota // The type has not been set; it cannot be created
	UNIQUE                            // Maps each value to one object; a second object with the value is rejected
	INDEX                             // Maps each value to every object that has it
	FOREIGN_KEY                       // Ensures that each value refers to an object in another collection
	VECTOR                            // Nearest neighbor search over embedding vectors
	SEARCH                            // Full-text search over string fields
	BLOOM                             // Probabilistic membership filter to skip lookups of absent values
)

var indexTypeNames = [7]string{
	"UNKNOWN", "UNIQUE", "INDEX", "FOREIGN_KEY",
	"VECTOR", "SEARCH", "BLOOM",
}

var (
	_ lani.Encodable             = (*Index)(nil)
	_ lani.Decodable             = (*Index)(nil)
	_ encoding.BinaryMarshaler   = (*Index)(nil)
	_ encoding.BinaryUnmarshaler = (*Index)(nil)
	_ io.WriterTo                = (*Index)(nil)
	_ io.ReaderFrom              = (*Index)(nil)
)

func (o *Index) Size() int {
	// ID (ULID), Name, Type (uint8), and the Field and Ref not nil bools
	size := 16 + sizeBytes(len(o.Name)) + 1 + 2
	if o.Field != nil {
		size += o.Field.Size()
	}
	if o.Ref != nil {
		size += o.Ref.Size()
	}
	return size
}

func (o *Index) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(o.ID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(o.Name); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(uint8(o.Type)); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(o.Field); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(o.Ref); err != nil {
		return n + m, err
	}
	n += m

	return n, nil
}

func (o *Index) Decode(d *lani.Decoder) (err error) {
	// Setup nested structs
	o.Field = &Field{}
	o.Ref = &Field{}

	if o.ID, err = d.DecodeULID(); err != nil {
		return err
	}

	if o.Name, err = d.DecodeString(); err != nil {
		return err
	}

	var t uint8
	if t, err = d.DecodeUint8(); err != nil {
		return err
	}
	o.Type = IndexType(t)

	if isNil, err := d.DecodeStruct(o.Field); err != nil {
		return err
	} else if isNil {
		o.Field = nil
	}

	if isNil, err := d.DecodeStruct(o.Ref); err != nil {
		return err
	} else if isNil {
		o.Ref = nil
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *Index) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *Index) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *Index) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *Index) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}

// Canonicalize replaces the name of the index with its canonical form (see
// CanonicalName), which is how it is stored.
func (o *Index) Canonicalize() {
	o.Name = CanonicalName(o.Name)
}

// Validate returns ValidationErrors that list every field of the index that prevents
// it from being created: a name that is not a valid identifier (see ValidateName), a
// type other than UNIQUE or INDEX, or a field that does not have a dot path name and a
// type that can be indexed. errors.Is reports ErrIndexType and ErrIndexField.
func (o *Index) Validate() error {
	return errors.ValidationError(nil, o.validate()...)
}

// Returns the field errors of the index, named by the fields of the index.
func (o *Index) validate() (fields []*errors.FieldError) {
	var err error
	if err = ValidateName(o.Name); err != nil {
		fields = append(fields, errors.InvalidField("name", err))
	}

	if o.Type != UNIQUE && o.Type != INDEX {
		fields = append(fields, errors.InvalidField("type", errors.ErrIndexType))
	}

	if !o.Field.indexable() {
		fields = append(fields, errors.InvalidField("field", errors.ErrIndexField))
	}
	return fields
}

// ParseIndexType parses the name of an index type, ignoring case and surrounding space.
// ErrUnknownIndexType is returned if the name is not an index type.
func ParseIndexType(s string) (IndexType, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	for i, name := range indexTypeNames {
		if s == name {
			return IndexType(i), nil
		}
	}
	return IndexTypeUnknown, errors.Fmt("%w: %q", ErrUnknownIndexType, s)
}

// String returns the name of the index type, or UNKNOWN if it is not an index type.
func (t IndexType) String() string {
	if int(t) < len(indexTypeNames) {
		return indexTypeNames[t]
	}
	return indexTypeNames[0]
}

// MarshalJSON writes the name of the index type. It has a value receiver so that index
// types that are not addressable are also written as names rather than numbers.
func (t IndexType) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.String())
}

func (t *IndexType) UnmarshalJSON(data []byte) (err error) {
	var alg string
	if err := json.Unmarshal(data, &alg); err != nil {
		return err
	}
	if *t, err = ParseIndexType(alg); err != nil {
		return err
	}
	return nil
}

func (t IndexType) Value() uint8 {
	return uint8(t)
}
