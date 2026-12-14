package metadata

import (
	"encoding"
	"io"
	"time"

	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/x/region"
)

//go:generate msgp
//msgp:timezone utc
//msgp:replace region.Region with:uint32

//===========================================================================
// Metadata Version
//===========================================================================

// Version describes one version of an object or collection. A tombstone version marks
// a deletion and stores no data. A destroyed version is a tombstone that also marks
// that the version history before it was removed (a destroy marker); Destroyed is
// only ever set along with Tombstone.
type Version struct {
	Scalar    lamport.Scalar  `json:"scalar" msg:"scalar"`
	Region    region.Region   `json:"region" msg:"region"`
	Parent    *lamport.Scalar `json:"parent,omitempty" msg:"parent,omitempty"`
	Tombstone bool            `json:"tombstone,omitempty" msg:"tombstone,omitempty"`
	Destroyed bool            `json:"destroyed,omitempty" msg:"destroyed,omitempty"`
	Created   time.Time       `json:"created,omitzero" msg:"created,omitzero"`
}

var (
	_ lani.Encodable             = (*Version)(nil)
	_ lani.Decodable             = (*Version)(nil)
	_ encoding.BinaryMarshaler   = (*Version)(nil)
	_ encoding.BinaryUnmarshaler = (*Version)(nil)
	_ io.WriterTo                = (*Version)(nil)
	_ io.ReaderFrom              = (*Version)(nil)
)

func (o *Version) Size() (s int) {
	s = o.Scalar.Size()
	s += lani.SizeUvarint(uint64(o.Region))

	// Parent not nil bool followed by the parent scalar
	s += 1
	if o.Parent != nil {
		s += o.Parent.Size()
	}

	s += 1 // Tombstone bool
	s += 1 // Destroyed bool
	s += lani.SizeTime(o.Created)
	return
}

func (o *Version) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = o.Scalar.Encode(e); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint32(uint32(o.Region)); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(o.Parent); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeBool(o.Tombstone); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeBool(o.Destroyed); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(o.Created); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (o *Version) Decode(d *lani.Decoder) (err error) {
	if err = o.Scalar.Decode(d); err != nil {
		return err
	}

	var regionID uint32
	if regionID, err = d.DecodeUint32(); err != nil {
		return err
	}
	o.Region = region.Region(regionID)

	var isNil bool
	o.Parent = &lamport.Scalar{}

	if isNil, err = d.DecodeStruct(o.Parent); err != nil {
		return err
	}

	if isNil {
		o.Parent = nil
	}

	if o.Tombstone, err = d.DecodeBool(); err != nil {
		return err
	}

	if o.Destroyed, err = d.DecodeBool(); err != nil {
		return err
	}

	if o.Created, err = d.DecodeTime(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *Version) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *Version) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *Version) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *Version) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}
