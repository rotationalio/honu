package metadata

import (
	"encoding"
	"fmt"
	"io"
	"strconv"
	"strings"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
)

//go:generate msgp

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

// ParseSchemaVersion parses a schema version formatted as name@major.minor.patch, such
// as vasp@1.2.0 (see String). The name is split from the version at the last @, so
// that the name can contain an @, and all three version numbers are required.
// ErrInvalidSchema is returned if the value cannot be parsed.
func ParseSchemaVersion(value string) (_ *SchemaVersion, err error) {
	at := strings.LastIndexByte(value, '@')
	if at <= 0 {
		return nil, errors.ErrInvalidSchema
	}

	parts := strings.Split(value[at+1:], ".")
	if len(parts) != 3 {
		return nil, errors.ErrInvalidSchema
	}

	var version [3]uint64
	for i, part := range parts {
		if version[i], err = strconv.ParseUint(part, 10, 32); err != nil {
			return nil, errors.ErrInvalidSchema
		}
	}

	return &SchemaVersion{
		Name:  value[:at],
		Major: uint32(version[0]),
		Minor: uint32(version[1]),
		Patch: uint32(version[2]),
	}, nil
}

// String formats the schema version as name@major.minor.patch, such as vasp@1.2.0,
// which ParseSchemaVersion parses.
func (o *SchemaVersion) String() string {
	return fmt.Sprintf("%s@%d.%d.%d", o.Name, o.Major, o.Minor, o.Patch)
}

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
