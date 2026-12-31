package metadata

import (
	"encoding"
	"io"

	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/ulid"
)

//go:generate msgp
//msgp:replace ulid.ULID with:[16]byte

//===========================================================================
// Access Control List
//===========================================================================

type AccessControl struct {
	ClientID    ulid.ULID `json:"client_id" msg:"client_id"`
	Permissions uint8     `json:"permissions" msg:"permissions"`
}

// AccessList is a list of access control entries.
type AccessList []*AccessControl

// IsZero reports whether the list is empty. msgp calls it for fields tagged omitzero,
// so that an empty list is omitted, as it is in JSON.
func (a AccessList) IsZero() bool {
	return len(a) == 0
}

var (
	_ lani.Encodable             = (*AccessControl)(nil)
	_ lani.Decodable             = (*AccessControl)(nil)
	_ encoding.BinaryMarshaler   = (*AccessControl)(nil)
	_ encoding.BinaryUnmarshaler = (*AccessControl)(nil)
	_ io.WriterTo                = (*AccessControl)(nil)
	_ io.ReaderFrom              = (*AccessControl)(nil)
)

const accessControlStaticSize = 17 // 16 bytes for ULID + 1 byte for permissions

func (o *AccessControl) Size() int {
	return accessControlStaticSize
}

func (o *AccessControl) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(o.ClientID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(o.Permissions); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (o *AccessControl) Decode(d *lani.Decoder) (err error) {
	if o.ClientID, err = d.DecodeULID(); err != nil {
		return err
	}

	if o.Permissions, err = d.DecodeUint8(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *AccessControl) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *AccessControl) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *AccessControl) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *AccessControl) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}
