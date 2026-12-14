package metadata

import (
	"encoding"
	"encoding/json"
	"io"
	"strings"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
)

//go:generate msgp

//===========================================================================
// Compression
//===========================================================================

// CompressionAlgorithm names the algorithm a client used to compress a document. The
// Level of a Compression must be in the range given for its algorithm.
type CompressionAlgorithm uint8

const (
	None     CompressionAlgorithm = 0 // no compression; level 0
	GZIP     CompressionAlgorithm = 1 // gzip (RFC 1952, compress/gzip); levels -2 to 9
	COMPRESS CompressionAlgorithm = 2 // LZW as used by Unix compress (compress/lzw); level 0
	DEFLATE  CompressionAlgorithm = 3 // raw DEFLATE (RFC 1951, compress/flate); levels -2 to 9
	BROTLI   CompressionAlgorithm = 4 // Brotli (RFC 7932, github.com/andybalholm/brotli); levels 0 to 11
	ZLIB     CompressionAlgorithm = 5 // DEFLATE with the zlib header and checksum (RFC 1950, compress/zlib); levels -2 to 9
	ZSTD     CompressionAlgorithm = 6 // Zstandard (RFC 8878, github.com/klauspost/compress/zstd); levels 0 to 22
	LZ4      CompressionAlgorithm = 7 // LZ4 frames (github.com/pierrec/lz4/v4); levels 0 to 9
	SNAPPY   CompressionAlgorithm = 8 // Snappy (github.com/klauspost/compress/snappy); level 0
	XZ       CompressionAlgorithm = 9 // xz (github.com/ulikunitz/xz); levels 0 to 9
)

// The name and the range of levels of each compression algorithm, indexed by its code.
// For GZIP, ZLIB, and DEFLATE, -2 is Huffman coding only, -1 is the default level, and
// 0 is no compression. For the other algorithms with levels, 0 is the default level.
var compressionAlgorithms = [...]struct {
	name     string
	min, max int64
}{
	None:     {"NONE", 0, 0},
	GZIP:     {"GZIP", -2, 9},
	COMPRESS: {"COMPRESS", 0, 0},
	DEFLATE:  {"DEFLATE", -2, 9},
	BROTLI:   {"BROTLI", 0, 11},
	ZLIB:     {"ZLIB", -2, 9},
	ZSTD:     {"ZSTD", 0, 22},
	LZ4:      {"LZ4", 0, 9},
	SNAPPY:   {"SNAPPY", 0, 0},
	XZ:       {"XZ", 0, 9},
}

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

// Validate returns ValidationErrors that list the fields of the compression that are
// not valid: an unknown algorithm, or a level outside the range of the algorithm.
// errors.Is reports ErrCompressionAlgorithm and ErrCompressionLevel.
func (o *Compression) Validate() error {
	return errors.ValidationError(nil, o.validate()...)
}

// Returns the field errors of the compression, named by the fields of the compression.
func (o *Compression) validate() (fields []*errors.FieldError) {
	if int(o.Algorithm) >= len(compressionAlgorithms) {
		return []*errors.FieldError{errors.InvalidField("algorithm", errors.ErrCompressionAlgorithm)}
	}

	alg := compressionAlgorithms[o.Algorithm]
	if o.Level < alg.min || o.Level > alg.max {
		var err error
		if alg.min == alg.max {
			err = errors.Fmt("%w: the level of %s must be %d", errors.ErrCompressionLevel, alg.name, alg.min)
		} else {
			err = errors.Fmt("%w: the level of %s must be from %d to %d", errors.ErrCompressionLevel, alg.name, alg.min, alg.max)
		}
		fields = append(fields, errors.InvalidField("level", err))
	}
	return fields
}

// ParseCompressionAlgorithm parses the name of a compression algorithm, ignoring case
// and surrounding space. ErrUnknownCompressionAlgorithm is returned if the name is not
// a compression algorithm.
func ParseCompressionAlgorithm(s string) (CompressionAlgorithm, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	for i, alg := range compressionAlgorithms {
		if s == alg.name {
			return CompressionAlgorithm(i), nil
		}
	}
	return None, errors.Fmt("%w: %q", ErrUnknownCompressionAlgorithm, s)
}

// String returns the name of the algorithm, or UNKNOWN if it is not an algorithm.
func (ca CompressionAlgorithm) String() string {
	if int(ca) < len(compressionAlgorithms) {
		return compressionAlgorithms[ca].name
	}
	return "UNKNOWN"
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
