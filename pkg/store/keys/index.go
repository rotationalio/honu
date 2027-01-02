package keys

import (
	"bytes"
	"encoding/binary"
	"math"
	"time"
	"uuid"

	"go.rtnl.ai/ulid"
)

// The bytes that end an escaped string or blob, and the bytes that a 0x00 byte inside of
// one is escaped as. The terminator sorts before every escaped byte, so a value sorts
// before every longer value that it is a prefix of.
var (
	terminator = []byte{0x00, 0x01}
	escapedNul = []byte{0x00, 0xff}
)

// The earliest and latest times that can be indexed: the times whose unix nanoseconds
// fit in an int64.
var (
	minTime = time.Unix(0, math.MinInt64)
	maxTime = time.Unix(0, math.MaxInt64)
)

// Index is the key of a value in an index: bytes that sort in the same order as the
// values, so that range and prefix scans over an index return values in order. There is
// a constructor for each type of value that can be indexed. Only the keys of values of
// the same type can be compared.
//
// Keys of strings and blobs have a variable length but end with a terminator, so that
// a key is never a prefix of another key; the keys of the other types have a fixed
// length.
type Index []byte

// Compare returns -1, 0, or +1 if the key sorts before, is equal to, or sorts after the
// other key, which is the order that the keys have in an index. It can be used to sort
// keys with slices.SortFunc(indexes, keys.Index.Compare).
func (i Index) Compare(other Index) int {
	return bytes.Compare(i, other)
}

// Equal reports whether the keys have the same bytes.
func (i Index) Equal(other Index) bool {
	return bytes.Equal(i, other)
}

// StringIndex returns the index key of a string.
func StringIndex(s string) Index {
	return BlobIndex([]byte(s))
}

// BlobIndex returns the index key of raw bytes. Nil and empty bytes have the same key.
func BlobIndex(b []byte) Index {
	return append(BlobPrefix(b), terminator...)
}

// StringPrefix returns the start of the index key of every string that begins with s:
// the key of s without its terminator.
func StringPrefix(s string) Index {
	return BlobPrefix([]byte(s))
}

// BlobPrefix returns the start of the index key of every blob that begins with b: the
// key of b without its terminator. Every 0x00 byte is escaped, so that the terminator
// cannot appear inside of a value.
func BlobPrefix(b []byte) (prefix Index) {
	for _, c := range b {
		if c == 0x00 {
			prefix = append(prefix, escapedNul...)
			continue
		}
		prefix = append(prefix, c)
	}
	return prefix
}

// ULIDIndex returns the index key of a ULID, which is its 16 bytes.
func ULIDIndex(u ulid.ULID) Index {
	return u.Bytes()
}

// UUIDIndex returns the index key of a UUID, which is its 16 bytes.
func UUIDIndex(u uuid.UUID) Index {
	return append(Index(nil), u[:]...)
}

// IntIndex returns the index key of a signed integer: big-endian with its sign bit
// flipped, so that negative numbers sort before positive numbers.
func IntIndex(n int64) Index {
	return UIntIndex(uint64(n) ^ (1 << 63))
}

// UIntIndex returns the index key of an unsigned integer, which is big-endian.
func UIntIndex(n uint64) Index {
	return binary.BigEndian.AppendUint64(nil, n)
}

// FloatIndex returns the index key of a float: its bits, big-endian, with every bit of
// a negative number flipped and only the sign bit of a positive number flipped, so that
// the bytes sort in numeric order. Negative zero has the key of zero, since the two are
// equal. ErrInvalidFloat is returned for NaN.
func FloatIndex(f float64) (Index, error) {
	if math.IsNaN(f) {
		return nil, ErrInvalidFloat
	}

	if f == 0 {
		f = 0
	}

	bits := math.Float64bits(f)
	if bits&(1<<63) != 0 {
		bits = ^bits
	} else {
		bits |= 1 << 63
	}
	return UIntIndex(bits), nil
}

// TimeIndex returns the index key of an instant, which is the key of its unix
// nanoseconds, so that the time zone does not change the key. ErrTimeRange is returned
// for times before 1677-09-21 or after 2262-04-11.
func TimeIndex(t time.Time) (Index, error) {
	if t.Before(minTime) || t.After(maxTime) {
		return nil, ErrTimeRange
	}
	return IntIndex(t.UnixNano()), nil
}

// BoolIndex returns the index key of a boolean; false sorts before true.
func BoolIndex(b bool) Index {
	if b {
		return Index{0x01}
	}
	return Index{0x00}
}
