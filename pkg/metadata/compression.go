package metadata

import (
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"go.rtnl.ai/honu/pkg/lani"
)

//go:generate msgp

//===========================================================================
// Compression
//===========================================================================

type CompressionAlgorithm uint8

const (
	None CompressionAlgorithm = iota
	GZIP
	COMPRESS
	DEFLATE
	BROTLI
)

type Compression struct {
	Algorithm CompressionAlgorithm `json:"algorithm" msg:"algorithm"`
	Level     int64                `json:"level,omitempty" msg:"level,omitempty"`
}

var (
	_ lani.Encodable             = (*Compression)(nil)
	_ lani.Decodable             = (*Compression)(nil)
	_ encoding.BinaryMarshaler   = (*Compression)(nil)
	_ encoding.BinaryUnmarshaler = (*Compression)(nil)
	_ io.WriterTo                = (*Compression)(nil)
	_ io.ReaderFrom              = (*Compression)(nil)
)

func (o *Compression) Size() int {
	// Algorithm (uint8) followed by the Level varint
	return 1 + lani.SizeVarint(o.Level)
}

func (o *Compression) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeUint8(uint8(o.Algorithm)); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeInt64(o.Level); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (o *Compression) Decode(d *lani.Decoder) (err error) {
	var a uint8
	if a, err = d.DecodeUint8(); err != nil {
		return err
	}
	o.Algorithm = CompressionAlgorithm(a)

	if o.Level, err = d.DecodeInt64(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *Compression) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *Compression) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *Compression) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *Compression) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}

func ParseCompressionAlgorithm(s string) (CompressionAlgorithm, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	switch s {
	case "NONE":
		return None, nil
	case "GZIP":
		return GZIP, nil
	case "COMPRESS":
		return COMPRESS, nil
	case "DEFLATE":
		return DEFLATE, nil
	case "BROTLI":
		return BROTLI, nil
	default:
		return 0, fmt.Errorf("%q is not a valid compression algorithm", s)
	}
}

func (ca CompressionAlgorithm) String() string {
	switch ca {
	case None:
		return "NONE"
	case GZIP:
		return "GZIP"
	case COMPRESS:
		return "COMPRESS"
	case DEFLATE:
		return "DEFLATE"
	case BROTLI:
		return "BROTLI"
	default:
		return "UNKNOWN"
	}
}

// MarshalJSON writes the name of the algorithm. It has a value receiver so that
// algorithms that are not addressable are also written as names rather than numbers.
func (ca CompressionAlgorithm) MarshalJSON() ([]byte, error) {
	return json.Marshal(ca.String())
}

func (ca *CompressionAlgorithm) UnmarshalJSON(data []byte) (err error) {
	var alg string
	if err := json.Unmarshal(data, &alg); err != nil {
		return err
	}
	if *ca, err = ParseCompressionAlgorithm(alg); err != nil {
		return err
	}
	return nil
}

func (ca CompressionAlgorithm) Value() uint8 {
	return uint8(ca)
}
