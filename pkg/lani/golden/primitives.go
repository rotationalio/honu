package golden

import (
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

// The directory of the primitive vectors in the archive. A primitive is never sent on
// its own, so its file is its bare encoding rather than a frame.
const primitives = "primitives"

// Primitive vector types.
const (
	TypeBytes        = "bytes"
	TypeString       = "string"
	TypeStringSlice  = "string_slice"
	TypeBool         = "bool"
	TypeUint8        = "uint8"
	TypeUint32       = "uint32"
	TypeUint64       = "uint64"
	TypeInt64        = "int64"
	TypeULID         = "ulid"
	TypeUUID         = "uuid"
	TypeTime         = "time"
	TypeNestedScalar = "nested:Scalar"
)

func init() {
	// Byte slices are hex in JSON; a nil slice is null.
	bare(primitives, TypeBytes, (*lani.Encoder).Encode, (*lani.Decoder).Decode, func(b []byte) any {
		if b == nil {
			return nil
		}
		return hex.EncodeToString(b)
	})

	bare(primitives, TypeString, (*lani.Encoder).EncodeString, (*lani.Decoder).DecodeString, identity[string])
	bare(primitives, TypeStringSlice, (*lani.Encoder).EncodeStringSlice, (*lani.Decoder).DecodeStringSlice, identity[[]string])
	bare(primitives, TypeBool, (*lani.Encoder).EncodeBool, (*lani.Decoder).DecodeBool, identity[bool])
	bare(primitives, TypeUint8, (*lani.Encoder).EncodeUint8, (*lani.Decoder).DecodeUint8, identity[uint8])
	bare(primitives, TypeUint32, (*lani.Encoder).EncodeUint32, (*lani.Decoder).DecodeUint32, identity[uint32])

	// 64-bit integers are decimal strings in JSON because many JSON parsers read
	// numbers as doubles, which cannot hold every 64-bit integer.
	bare(primitives, TypeUint64, (*lani.Encoder).EncodeUint64, (*lani.Decoder).DecodeUint64, func(n uint64) any {
		return strconv.FormatUint(n, 10)
	})
	bare(primitives, TypeInt64, (*lani.Encoder).EncodeInt64, (*lani.Decoder).DecodeInt64, func(n int64) any {
		return strconv.FormatInt(n, 10)
	})

	bare(primitives, TypeULID, (*lani.Encoder).EncodeULID, (*lani.Decoder).DecodeULID, func(u ulid.ULID) any {
		return u.String()
	})
	bare(primitives, TypeUUID, (*lani.Encoder).EncodeUUID, (*lani.Decoder).DecodeUUID, func(u uuid.UUID) any {
		return u.String()
	})

	// Times are RFC 3339 with as many fractional digits as they need, up to
	// nanoseconds; the zero time is null. Decoded times are always in UTC.
	bare(primitives, TypeTime, (*lani.Encoder).EncodeTime, (*lani.Decoder).DecodeTime, func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.Format(time.RFC3339Nano)
	})

	// A nested struct is a not-nil flag followed by the fields of the struct. A lamport
	// scalar is the nested struct in the primitive vectors because it is the smallest:
	// it is the parent of a version. Scalars are PID.VID in JSON; a nil scalar is null.
	bare(primitives, TypeNestedScalar, encodeScalar, decodeScalar, func(s *lamport.Scalar) any {
		if s == nil {
			return nil
		}
		return s.String()
	})
}

func identity[T any](v T) any { return v }

func encodeScalar(e *lani.Encoder, s *lamport.Scalar) (int, error) {
	return e.EncodeStruct(s)
}

func decodeScalar(d *lani.Decoder) (*lamport.Scalar, error) {
	s := &lamport.Scalar{}
	isNil, err := d.DecodeStruct(s)
	if err != nil || isNil {
		return nil, err
	}
	return s, nil
}

// Returns the primitive vectors: the edge cases of every primitive encoding.
func primitiveVectors() []Vector {
	return []Vector{
		// Byte slices
		{Name: "bytes-nil", Type: TypeBytes, Value: []byte(nil), Description: "a nil byte slice is a length of zero"},
		Vector{Name: "bytes-empty", Type: TypeBytes, Value: []byte{}, Description: "an empty byte slice is a length of zero and decodes as nil"}.DecodesAs([]byte(nil)),
		{Name: "bytes-short", Type: TypeBytes, Value: []byte("honu"), Description: "a one-byte length followed by the bytes"},
		{Name: "bytes-128", Type: TypeBytes, Value: sequence(128), Description: "128 bytes need a two-byte uvarint length"},

		// Strings
		{Name: "string-empty", Type: TypeString, Value: "", Description: "an empty string is a length of zero"},
		{Name: "string-ascii", Type: TypeString, Value: "honu", Description: "a one-byte length followed by the bytes of the string"},
		{Name: "string-utf8", Type: TypeString, Value: "honu 🐢 lani", Description: "the length counts UTF-8 bytes, not characters"},
		{Name: "string-300", Type: TypeString, Value: strings.Repeat("abc", 100), Description: "300 bytes need a two-byte uvarint length"},

		// String slices
		{Name: "string_slice-nil", Type: TypeStringSlice, Value: []string(nil), Description: "a nil slice is a count of zero"},
		Vector{Name: "string_slice-empty", Type: TypeStringSlice, Value: []string{}, Description: "an empty slice is a count of zero and decodes as nil"}.DecodesAs([]string(nil)),
		{Name: "string_slice-one", Type: TypeStringSlice, Value: []string{"honu"}, Description: "a count followed by each string as a length and its bytes"},
		{Name: "string_slice-empty-strings", Type: TypeStringSlice, Value: []string{"honu", "", "lani"}, Description: "an empty string in a slice is a length of zero"},

		// Booleans
		{Name: "bool-false", Type: TypeBool, Value: false, Description: "false is the byte 00"},
		{Name: "bool-true", Type: TypeBool, Value: true, Description: "true is the byte 01"},

		// Unsigned integers
		{Name: "uint8-zero", Type: TypeUint8, Value: uint8(0), Description: "a uint8 is one raw byte"},
		{Name: "uint8-max", Type: TypeUint8, Value: uint8(math.MaxUint8), Description: "a uint8 is one raw byte, not a uvarint"},
		{Name: "uint32-zero", Type: TypeUint32, Value: uint32(0), Description: "a uint32 is a uvarint"},
		{Name: "uint32-127", Type: TypeUint32, Value: uint32(127), Description: "the largest one-byte uvarint"},
		{Name: "uint32-128", Type: TypeUint32, Value: uint32(128), Description: "the smallest two-byte uvarint"},
		{Name: "uint32-300", Type: TypeUint32, Value: uint32(300), Description: "a two-byte uvarint, least significant group first"},
		{Name: "uint32-max", Type: TypeUint32, Value: uint32(math.MaxUint32), Description: "the largest uint32 is a five-byte uvarint"},
		{Name: "uint64-zero", Type: TypeUint64, Value: uint64(0), Description: "a uint64 is a uvarint"},
		{Name: "uint64-16384", Type: TypeUint64, Value: uint64(16384), Description: "the smallest three-byte uvarint"},
		{Name: "uint64-max", Type: TypeUint64, Value: uint64(math.MaxUint64), Description: "the largest uint64 is a ten-byte uvarint"},

		// Signed integers
		{Name: "int64-zero", Type: TypeInt64, Value: int64(0), Description: "an int64 is a zig-zag varint"},
		{Name: "int64-negative-one", Type: TypeInt64, Value: int64(-1), Description: "zig-zag encodes -1 as 1"},
		{Name: "int64-one", Type: TypeInt64, Value: int64(1), Description: "zig-zag encodes 1 as 2"},
		{Name: "int64-negative-64", Type: TypeInt64, Value: int64(-64), Description: "the smallest one-byte varint"},
		{Name: "int64-64", Type: TypeInt64, Value: int64(64), Description: "the smallest positive two-byte varint"},
		{Name: "int64-min", Type: TypeInt64, Value: int64(math.MinInt64), Description: "the smallest int64 is a ten-byte varint"},
		{Name: "int64-max", Type: TypeInt64, Value: int64(math.MaxInt64), Description: "the largest int64 is a ten-byte varint"},

		// ULIDs
		{Name: "ulid-zero", Type: TypeULID, Value: ulid.ULID{}, Description: "a ULID is 16 bytes; the zero ULID is all zeros"},
		{Name: "ulid-value", Type: TypeULID, Value: ulid.MustParse("01JZ8V4X3B5N8R9T2K7M6P4Q1S"), Description: "a ULID is its 16 bytes, most significant first"},
		{Name: "ulid-max", Type: TypeULID, Value: ulid.MustParse("7ZZZZZZZZZZZZZZZZZZZZZZZZZ"), Description: "the largest ULID is 16 bytes of ff"},

		// UUIDs
		{Name: "uuid-nil", Type: TypeUUID, Value: uuid.Nil(), Description: "a UUID is 16 bytes; the nil UUID is all zeros"},
		{Name: "uuid-value", Type: TypeUUID, Value: uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479"), Description: "a UUID is its 16 bytes in the order of its string form"},
		{Name: "uuid-max", Type: TypeUUID, Value: uuid.Max(), Description: "the max UUID is 16 bytes of ff"},

		// Times
		{Name: "time-zero", Type: TypeTime, Value: time.Time{}, Description: "the zero time is the varint 0"},
		{Name: "time-seconds", Type: TypeTime, Value: time.Date(2025, time.September, 16, 12, 0, 0, 0, time.UTC), Description: "a time is a zig-zag varint of unix nanoseconds"},
		{Name: "time-nanoseconds", Type: TypeTime, Value: time.Date(2025, time.September, 16, 12, 0, 0, 123456789, time.UTC), Description: "times keep nanosecond precision"},
		{Name: "time-milliseconds", Type: TypeTime, Value: time.Date(2025, time.September, 16, 12, 0, 0, 500000000, time.UTC), Description: "JSON drops trailing zeros from the fraction"},
		{Name: "time-before-epoch", Type: TypeTime, Value: time.Date(1969, time.July, 20, 20, 17, 40, 0, time.UTC), Description: "a time before 1970 is negative"},
		{Name: "time-after-epoch", Type: TypeTime, Value: time.Unix(0, 1).UTC(), Description: "the epoch itself is reserved for the zero time, but one nanosecond after it is not"},
		Vector{Name: "time-offset", Type: TypeTime, Value: time.Date(2025, time.September, 16, 8, 0, 0, 0, time.FixedZone("EDT", -4*60*60)), Description: "the time zone is not encoded: times decode in UTC"}.DecodesAs(time.Date(2025, time.September, 16, 12, 0, 0, 0, time.UTC)),
		{Name: "time-min", Type: TypeTime, Value: time.Unix(0, math.MinInt64).UTC(), Description: "the earliest time that can be encoded"},
		{Name: "time-max", Type: TypeTime, Value: time.Unix(0, math.MaxInt64).UTC(), Description: "the latest time that can be encoded"},

		// Nested structs
		{Name: "nested-nil", Type: TypeNestedScalar, Value: (*lamport.Scalar)(nil), Description: "a nil struct is the not-nil flag 00 with no fields"},
		{Name: "nested-zero", Type: TypeNestedScalar, Value: &lamport.Scalar{}, Description: "a struct of zero values is not nil: the flag 01 is followed by its fields"},
		{Name: "nested-value", Type: TypeNestedScalar, Value: &lamport.Scalar{PID: 8, VID: 12}, Description: "the flag 01 followed by the fields, with no length"},
		{Name: "nested-max", Type: TypeNestedScalar, Value: &lamport.Scalar{PID: math.MaxUint32, VID: math.MaxUint64}, Description: "the fields of a struct are uvarints of any length"},
	}
}

// Returns n bytes that count up from zero.
func sequence(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i)
	}
	return out
}
