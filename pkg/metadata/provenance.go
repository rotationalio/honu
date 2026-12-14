package metadata

import (
	"encoding"
	"io"
	"net"

	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/ulid"
)

//go:generate msgp
//msgp:replace ulid.ULID with:[16]byte
//msgp:replace net.IP with:[]byte

//===========================================================================
// Provenance
//===========================================================================

type Publisher struct {
	PublisherID ulid.ULID `json:"publisher_id" msg:"publisher_id"`
	ClientID    ulid.ULID `json:"client_id" msg:"client_id"`
	IPAddress   net.IP    `json:"ipaddr" msg:"ipaddr"`
	UserAgent   string    `json:"user_agent,omitempty" msg:"user_agent,omitempty"`
}

var (
	_ lani.Encodable             = (*Publisher)(nil)
	_ lani.Decodable             = (*Publisher)(nil)
	_ encoding.BinaryMarshaler   = (*Publisher)(nil)
	_ encoding.BinaryUnmarshaler = (*Publisher)(nil)
	_ io.WriterTo                = (*Publisher)(nil)
	_ io.ReaderFrom              = (*Publisher)(nil)
)

func (o *Publisher) Size() (s int) {
	s = 16 + 16 // PublisherID and ClientID (ULIDs)
	s += sizeBytes(len(o.IPAddress))
	s += sizeBytes(len(o.UserAgent))
	return
}

func (o *Publisher) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(o.PublisherID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(o.ClientID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.Encode(o.IPAddress); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(o.UserAgent); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (o *Publisher) Decode(d *lani.Decoder) (err error) {
	if o.PublisherID, err = d.DecodeULID(); err != nil {
		return err
	}

	if o.ClientID, err = d.DecodeULID(); err != nil {
		return err
	}

	var ip []byte
	if ip, err = d.Decode(); err != nil {
		return err
	}
	o.IPAddress = net.IP(ip)

	if o.UserAgent, err = d.DecodeString(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *Publisher) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *Publisher) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *Publisher) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *Publisher) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}
