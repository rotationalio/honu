package index

import (
	"encoding/binary"
	"math"
	"time"
	"uuid"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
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

// EncodeKey returns the index key of a value of the field type: bytes that sort in the
// same order as the values, so that range and prefix scans over the keys return values
// in order. The value must have the Go type of the field type:
//
//   - STRING: string
//   - BLOB: []byte
//   - ULID: ulid.ULID
//   - UUID: uuid.UUID
//   - INT: int64
//   - UINT: uint64
//   - FLOAT: float64, which must not be NaN
//   - TIME: time.Time, between 1677-09-21 and 2262-04-11
//   - BOOL: bool
//
// Keys of strings and blobs have a variable length but end with a terminator, so that
// a key is never a prefix of another key; the keys of the other types have a fixed
// length. ErrUnsupportedFieldType is returned for VECTOR fields and unknown types, and
// ErrValueType if the value does not have the Go type of the field type.
func EncodeKey(fieldType metadata.FieldType, value any) (_ []byte, err error) {
	switch fieldType {
	case metadata.StringField:
		s, ok := value.(string)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return append(escape(nil, []byte(s)), terminator...), nil

	case metadata.BlobField:
		b, ok := value.([]byte)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return append(escape(nil, b), terminator...), nil

	case metadata.ULIDField:
		u, ok := value.(ulid.ULID)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return u.Bytes(), nil

	case metadata.UUIDField:
		u, ok := value.(uuid.UUID)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return append([]byte(nil), u[:]...), nil

	case metadata.IntField:
		n, ok := value.(int64)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return encodeInt(n), nil

	case metadata.UIntField:
		n, ok := value.(uint64)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return binary.BigEndian.AppendUint64(nil, n), nil

	case metadata.FloatField:
		f, ok := value.(float64)
		if !ok {
			return nil, errValueType(fieldType, value)
		}
		return encodeFloat(f)

	case metadata.TimeField:
		t, ok := value.(time.Time)
		if !ok {
			return nil, errValueType(fieldType, value)
		}

		if t.Before(minTime) || t.After(maxTime) {
			return nil, ErrTimeRange
		}
		return encodeInt(t.UnixNano()), nil

	case metadata.BoolField:
		b, ok := value.(bool)
		if !ok {
			return nil, errValueType(fieldType, value)
		}

		if b {
			return []byte{0x01}, nil
		}
		return []byte{0x00}, nil

	default:
		return nil, errors.Fmt("%w: %s", ErrUnsupportedFieldType, fieldType)
	}
}

// EncodePrefix returns the start of the index key of every string or blob that begins
// with the value: the key of the value without its terminator. ErrNoPrefix is returned
// for the other field types, whose keys have a fixed length.
func EncodePrefix(fieldType metadata.FieldType, value any) ([]byte, error) {
	switch fieldType {
	case metadata.StringField, metadata.BlobField:
		key, err := EncodeKey(fieldType, value)
		if err != nil {
			return nil, err
		}
		return key[:len(key)-len(terminator)], nil
	default:
		return nil, ErrNoPrefix
	}
}

// Appends the bytes to dst with every 0x00 byte escaped, so that the terminator cannot
// appear inside of an escaped value.
func escape(dst, b []byte) []byte {
	for _, c := range b {
		if c == 0x00 {
			dst = append(dst, escapedNul...)
			continue
		}
		dst = append(dst, c)
	}
	return dst
}

// Returns the int64 big-endian with its sign bit flipped, so that negative numbers sort
// before positive numbers.
func encodeInt(n int64) []byte {
	return binary.BigEndian.AppendUint64(nil, uint64(n)^(1<<63))
}

// Returns the bits of the float64 big-endian, with every bit of a negative number
// flipped and only the sign bit of a positive number flipped, so that the bytes sort in
// numeric order. Negative zero is indexed as zero, since the two are equal.
func encodeFloat(f float64) ([]byte, error) {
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
	return binary.BigEndian.AppendUint64(nil, bits), nil
}

func errValueType(fieldType metadata.FieldType, value any) error {
	return &ValueTypeError{FieldType: fieldType, Value: value}
}
