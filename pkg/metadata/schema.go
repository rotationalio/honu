package metadata

import (
	"encoding"
	"io"

	"go.rtnl.ai/honu/pkg/lani"
)

//===========================================================================
// Schema Version
//===========================================================================

type SchemaVersion struct {
	Name  string `json:"name" msg:"name"`
	Major uint32 `json:"major" msg:"major"`
	Minor uint32 `json:"minor" msg:"minor"`
	Patch uint32 `json:"patch" msg:"patch"`
}

var (
	_ lani.Encodable             = (*SchemaVersion)(nil)
	_ lani.Decodable             = (*SchemaVersion)(nil)
	_ encoding.BinaryMarshaler   = (*SchemaVersion)(nil)
	_ encoding.BinaryUnmarshaler = (*SchemaVersion)(nil)
	_ io.WriterTo                = (*SchemaVersion)(nil)
	_ io.ReaderFrom              = (*SchemaVersion)(nil)
)

func (o *SchemaVersion) Size() (s int) {
	s = sizeBytes(len(o.Name))
	s += lani.SizeUvarint(uint64(o.Major))
	s += lani.SizeUvarint(uint64(o.Minor))
	s += lani.SizeUvarint(uint64(o.Patch))
	return
}

func (o *SchemaVersion) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeString(o.Name); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint32(o.Major); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint32(o.Minor); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint32(o.Patch); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (o *SchemaVersion) Decode(d *lani.Decoder) (err error) {
	if o.Name, err = d.DecodeString(); err != nil {
		return err
	}

	if o.Major, err = d.DecodeUint32(); err != nil {
		return err
	}

	if o.Minor, err = d.DecodeUint32(); err != nil {
		return err
	}

	if o.Patch, err = d.DecodeUint32(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *SchemaVersion) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *SchemaVersion) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *SchemaVersion) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *SchemaVersion) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}
