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

// Indexes are nested btree buckets inside of collections that allow for efficient
// lookups of objects based on specific attributes and aid in querying and retrieval.
// Index metadata defines how the index is structured and what it contains.
type Index struct {
	ID    ulid.ULID `json:"id" msg:"id"`
	Name  string    `json:"name" msg:"name"`
	Type  IndexType `json:"type" msg:"type"`
	Field *Field    `json:"field" msg:"field"`
	Ref   *Field    `json:"ref" msg:"ref"`
}

type IndexType uint8

const (
	IndexTypeUnknown IndexType = iota
	UNIQUE                     // Enforces uniqueness of indexed values
	INDEX                      // Non-unique index for faster lookups
	FOREIGN_KEY                // Ensures referential integrity between collections
	VECTOR                     // Vector index for semantic search
	SEARCH                     // Full-text search index
	COLUMN                     // Stores data in a columnar format for aggregations
	BLOOM                      // Probabilistic data structure for membership queries
)

var indexTypeNames = [8]string{
	"UNKNOWN", "UNIQUE", "INDEX", "FOREIGN_KEY",
	"VECTOR", "SEARCH", "COLUMN", "BLOOM",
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

func ParseIndexType(s string) (IndexType, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	for i, name := range indexTypeNames {
		if s == name {
			return IndexType(i), nil
		}
	}
	return IndexType(0), fmt.Errorf("unknown index type: %q", s)
}

func (t IndexType) String() string {
	if int(t) < len(indexTypeNames) {
		return indexTypeNames[t]
	}
	return indexTypeNames[0]
}

func (t *IndexType) MarshalJSON() ([]byte, error) {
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
