package lamport

import (
	"bytes"
	"encoding"
	"fmt"
	"io"
	"regexp"
	"strconv"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
)

//go:generate msgp

// A lamport scalar indicates a timestamp or version in a vector clock that provides a
// "happens before" relationship between two scalars and is used to create distributed
// version numbers for eventually consistent systems and uses a "latest writer wins"
// policy to determine how to solve conflicts.
//
// Each scalar is 12 bytes and is composed of an 4 byte PID which should be unique to
// every process in the system, and an 8 byte monotonically increasing VID that
// represents the next latest version. In the case of a scalar with the same VID, the
// scalar with the smaller PID happens before the scalar with the larger PID (e.g.
// newer processes, processes with bigger PIDs, win ties).
type Scalar struct {
	PID uint32 `msg:"pid"`
	VID uint64 `msg:"vid"`
}

var (
	zero                            = &Scalar{0, 0}
	scre                            = regexp.MustCompile(`^(\d+)\.(\d+)$`)
	_    lani.Encodable             = (*Scalar)(nil)
	_    lani.Decodable             = (*Scalar)(nil)
	_    encoding.BinaryMarshaler   = (*Scalar)(nil)
	_    encoding.BinaryUnmarshaler = (*Scalar)(nil)
	_    encoding.TextMarshaler     = (*Scalar)(nil)
	_    encoding.TextUnmarshaler   = (*Scalar)(nil)
	_    io.WriterTo                = (*Scalar)(nil)
	_    io.ReaderFrom              = (*Scalar)(nil)
)

var (
	ErrInvalidFormat = errors.New("could not parse text representation of a scalar")
)

// Parse a version in the form PID.VID using decimal notation, such as 8.12, from a
// client (e.g. a version in a request path). ErrInvalidVersion, a 400 status error, is
// returned if the version cannot be parsed (see UnmarshalText).
func Parse(value string) (version Scalar, err error) {
	if err = version.UnmarshalText([]byte(value)); err != nil {
		return Scalar{}, errors.ErrInvalidVersion
	}
	return version, nil
}

// Compare returns an integer comparing two scalars using a happens before relationship.
// The result will be 0 if a == b, -1 if a < b (e.g. a happens before b), and
// +1 if a > b (e.g. b happens before a). A nil argument is equivalent to a zero scalar.
func Compare(a, b *Scalar) int {
	if a == nil && b == nil {
		return 0
	}

	if a == nil {
		a = zero
	}

	if b == nil {
		b = zero
	}

	if a.VID == b.VID {
		switch {
		case a.PID < b.PID:
			return -1
		case a.PID > b.PID:
			return 1
		default:
			return 0
		}
	}

	if a.VID > b.VID {
		return 1
	}
	return -1
}

// Returns true if the scalar is the zero-valued scalar (0.0)
func (s *Scalar) IsZero() bool {
	return s.PID == 0 && s.VID == 0
}

// Returns true if the scalar is equal to the input scalar.
func (s *Scalar) Equals(o *Scalar) bool {
	return Compare(s, o) == 0
}

// Returns true if the scalar is less than the input scalar (e.g. this scalar happens
// before the input scalar).
func (s *Scalar) Before(o *Scalar) bool {
	return Compare(s, o) < 0
}

// Returns true if the scalar is grater than the input scalar (e.g. the input scalar
// hapens before this scalar).
func (s *Scalar) After(o *Scalar) bool {
	return Compare(s, o) > 0
}

func (s *Scalar) Size() int {
	return lani.SizeUvarint(uint64(s.PID)) + lani.SizeUvarint(s.VID)
}

func (s *Scalar) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeUint32(s.PID); err != nil {
		return n, err
	}
	n += m

	if m, err = e.EncodeUint64(s.VID); err != nil {
		return n, err
	}
	n += m

	return n, nil
}

func (s *Scalar) Decode(d *lani.Decoder) (err error) {
	if s.PID, err = d.DecodeUint32(); err != nil {
		return err
	}

	if s.VID, err = d.DecodeUint64(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (s *Scalar) MarshalBinary() ([]byte, error) {
	return lani.Marshal(s)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (s *Scalar) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, s)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (s *Scalar) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, s)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (s *Scalar) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, s)
}

func (s *Scalar) MarshalText() (_ []byte, err error) {
	return []byte(s.String()), nil
}

// UnmarshalText parses a version in the form PID.VID using decimal notation, where the
// PID is an unsigned 32 bit integer and the VID an unsigned 64 bit integer. The text
// can come from a client (such as an ETag or a version in a request path), so a PID
// or VID that does not fit returns ErrInvalidFormat; the scalar is only modified if
// the text is valid.
func (s *Scalar) UnmarshalText(text []byte) (err error) {
	if !scre.Match(text) {
		return ErrInvalidFormat
	}

	parts := bytes.Split(text, []byte{'.'})

	var pid, vid uint64
	if pid, err = strconv.ParseUint(string(parts[0]), 10, 32); err != nil {
		return ErrInvalidFormat
	}

	if vid, err = strconv.ParseUint(string(parts[1]), 10, 64); err != nil {
		return ErrInvalidFormat
	}

	s.PID, s.VID = uint32(pid), vid
	return nil
}

// ETag returns the version as a strong HTTP entity tag: the version in the form PID.VID
// in double quotes, e.g. "8.12". UnmarshalText parses the version between the quotes.
func (s *Scalar) ETag() string {
	return strconv.Quote(s.String())
}

// Returns a scalar version representation in the form PID.VID using decimal notation.
func (s *Scalar) String() string {
	return fmt.Sprintf("%d.%d", s.PID, s.VID)
}

//===========================================================================
// Sort Interface
//===========================================================================

type Scalars []*Scalar

func (s Scalars) Len() int           { return len(s) }
func (s Scalars) Less(i, j int) bool { return s[i].Before(s[j]) }
func (s Scalars) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }
