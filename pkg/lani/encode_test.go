package lani

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"go.rtnl.ai/ulid"
)

//===========================================================================
// Test Helpers
//===========================================================================

var errTestEncode = errors.New("test encode failure")

// seq returns n bytes that count up from zero, so that a byte that is moved or
// dropped by the encoder is detected.
func seq(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i)
	}
	return out
}

// fill returns n copies of the byte c.
func fill(c byte, n int) []byte {
	return bytes.Repeat([]byte{c}, n)
}

// wire concatenates the parts of an expected encoding.
func wire(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}

// wantUvarintLen is the number of bytes in the uvarint encoding of x. It is
// computed by hand so that Size() in these tests is independent of the encoder.
func wantUvarintLen(x uint64) int {
	n := 1
	for x >= 0x80 {
		x >>= 7
		n++
	}
	return n
}

// person is an Encodable and Decodable with a pointer receiver whose Size() is
// the exact number of bytes that Encode writes.
type person struct {
	id   uint64
	name string
}

func (p *person) Size() int {
	return wantUvarintLen(p.id) + wantUvarintLen(uint64(len(p.name))) + len(p.name)
}

func (p *person) Encode(e *Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeUint64(p.id); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(p.name); err != nil {
		return n + m, err
	}
	return n + m, nil
}

func (p *person) Decode(d *Decoder) (err error) {
	if p.id, err = d.DecodeUint64(); err != nil {
		return err
	}
	p.name, err = d.DecodeString()
	return err
}

// flag is an Encodable with a value receiver, it can never be nil.
type flag uint8

func (f flag) Size() int                      { return 1 }
func (f flag) Encode(e *Encoder) (int, error) { return e.EncodeUint8(uint8(f)) }

// blob, table and thunk are Encodables whose kinds (slice, map, func) can be nil.
type (
	blob  []byte
	table map[string]string
	thunk func() byte
)

func (b blob) Size() int                      { return wantUvarintLen(uint64(len(b))) + len(b) }
func (b blob) Encode(e *Encoder) (int, error) { return e.Encode(b) }

func (t table) Size() int                      { return 1 }
func (t table) Encode(e *Encoder) (int, error) { return e.EncodeUint8(uint8(len(t))) }

func (f thunk) Size() int                      { return 1 }
func (f thunk) Encode(e *Encoder) (int, error) { return e.EncodeByte(f()) }

// failing is an Encodable that writes two bytes and then fails.
type failing struct{}

func (failing) Size() int { return 2 }

func (failing) Encode(e *Encoder) (int, error) {
	n, _ := e.EncodeFixed([]byte{0xee, 0xee})
	return n, errTestEncode
}

// The states that an encoder can be in when a value is encoded. Every encoding
// test runs in every state because the encoder writes into its buffer through
// different code paths depending on where the read offset is and how much
// capacity remains.
var encoderStates = []struct {
	name  string
	setup func() (e *Encoder, unread []byte)
}{
	{
		// No buffer has been allocated.
		name:  "zero value",
		setup: func() (*Encoder, []byte) { return &Encoder{}, nil },
	},
	{
		// Data that has not been read yet precedes the value.
		name: "unread data",
		setup: func() (*Encoder, []byte) {
			e := &Encoder{}
			e.EncodeFixed([]byte{0xa0, 0xa1, 0xa2})
			return e, []byte{0xa0, 0xa1, 0xa2}
		},
	},
	{
		// There is no spare capacity, the buffer must be reallocated.
		name: "full buffer",
		setup: func() (*Encoder, []byte) {
			e := NewEncoder(make([]byte, 0, 8))
			e.EncodeFixed(fill(0xb0, 8))
			return e, fill(0xb0, 8)
		},
	},
	{
		// Everything written so far has been read: 40 of 64 bytes are consumed.
		name: "consumed data",
		setup: func() (*Encoder, []byte) {
			e := &Encoder{}
			e.EncodeFixed(fill(0xc0, 40))
			e.Bytes()
			return e, nil
		},
	},
	{
		// Unread data follows consumed data: 40 of 64 bytes are consumed and 10
		// are unread, so writes of 15 to 22 bytes slide the unread data down.
		name: "consumed and unread data",
		setup: func() (*Encoder, []byte) {
			e := &Encoder{}
			e.EncodeFixed(fill(0xd0, 40))
			e.Bytes()
			e.EncodeFixed(fill(0xd1, 10))
			return e, fill(0xd1, 10)
		},
	},
}

type encodeTest struct {
	name   string
	encode func(e *Encoder) (int, error)
	want   []byte
}

// Runs each encode test in every encoder state and checks the bytes written,
// the number of bytes reported and that data that was already in the encoder is
// neither modified nor returned twice.
func runEncodeTests(t *testing.T, tests []encodeTest) {
	t.Helper()

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, state := range encoderStates {
				t.Run(state.name, func(t *testing.T) {
					e, unread := state.setup()

					n, err := tc.encode(e)
					if err != nil {
						t.Fatalf("unexpected error: %v", err)
					}

					if n != len(tc.want) {
						t.Errorf("unexpected number of bytes reported: want %d, got %d", len(tc.want), n)
					}

					if want := len(unread) + len(tc.want); e.Len() != want {
						t.Errorf("unexpected Len(): want %d, got %d", want, e.Len())
					}

					checkInvariants(t, e)

					want := wire(unread, tc.want)
					if got := e.Bytes(); !bytes.Equal(got, want) {
						t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
					}

					if e.Len() != 0 {
						t.Errorf("expected Len() to be 0 after Bytes(), got %d", e.Len())
					}
				})
			}
		})
	}
}

// The read offset must never pass the end of the data and the data must never
// pass the end of the buffer.
func checkInvariants(t *testing.T, e *Encoder) {
	t.Helper()
	if e.off < 0 || e.off > len(e.buf) || len(e.buf) > cap(e.buf) {
		t.Fatalf("encoder invariant violated: off=%d len=%d cap=%d", e.off, len(e.buf), cap(e.buf))
	}
}

// Returns the value that the function panics with or nil if it does not panic.
func catch(fn func()) (r any) {
	defer func() { r = recover() }()
	fn()
	return nil
}

//===========================================================================
// Wire Format
//
// The expected bytes in these tests are written out by hand wherever it is
// practical so that they are independent of the implementation.
//===========================================================================

func TestEncode(t *testing.T) {
	frame := func(p []byte) func(*Encoder) (int, error) {
		return func(e *Encoder) (int, error) { return e.Encode(p) }
	}

	runEncodeTests(t, []encodeTest{
		{name: "nil", encode: frame(nil), want: []byte{0x00}},
		{name: "empty", encode: frame([]byte{}), want: []byte{0x00}},
		{name: "one byte", encode: frame([]byte{0xff}), want: []byte{0x01, 0xff}},
		{name: "short", encode: frame([]byte("abc")), want: []byte{0x03, 'a', 'b', 'c'}},
		{name: "slides unread data", encode: frame(seq(18)), want: wire([]byte{0x12}, seq(18))},
		{name: "small buffer size", encode: frame(seq(64)), want: wire([]byte{0x40}, seq(64))},
		{name: "longest one byte length", encode: frame(seq(127)), want: wire([]byte{0x7f}, seq(127))},
		{name: "shortest two byte length", encode: frame(seq(128)), want: wire([]byte{0x80, 0x01}, seq(128))},
		{name: "longest two byte length", encode: frame(seq(16383)), want: wire([]byte{0xff, 0x7f}, seq(16383))},
		{name: "shortest three byte length", encode: frame(seq(16384)), want: wire([]byte{0x80, 0x80, 0x01}, seq(16384))},
	})
}

func TestEncodeString(t *testing.T) {
	str := func(s string) func(*Encoder) (int, error) {
		return func(e *Encoder) (int, error) { return e.EncodeString(s) }
	}

	long := strings.Repeat("x", 300)

	runEncodeTests(t, []encodeTest{
		{name: "empty", encode: str(""), want: []byte{0x00}},
		{name: "ascii", encode: str("abc"), want: []byte{0x03, 'a', 'b', 'c'}},
		{name: "length is in bytes not runes", encode: str("héllo"), want: []byte{0x06, 'h', 0xc3, 0xa9, 'l', 'l', 'o'}},
		{name: "invalid utf8 is preserved", encode: str("\xff\xfe"), want: []byte{0x02, 0xff, 0xfe}},
		{name: "embedded nul", encode: str("a\x00b"), want: []byte{0x03, 'a', 0x00, 'b'}},
		{name: "two byte length", encode: str(long), want: wire([]byte{0xac, 0x02}, []byte(long))},
	})
}

func TestEncodeStringSlice(t *testing.T) {
	strs := func(s []string) func(*Encoder) (int, error) {
		return func(e *Encoder) (int, error) { return e.EncodeStringSlice(s) }
	}

	// 130 strings requires a two byte count.
	many := make([]string, 130)
	manyWant := []byte{0x82, 0x01}
	for i := range many {
		many[i] = string(rune('a' + i%26))
		manyWant = append(manyWant, 0x01, byte('a'+i%26))
	}

	long := strings.Repeat("y", 200)

	runEncodeTests(t, []encodeTest{
		{name: "nil", encode: strs(nil), want: []byte{0x00}},
		{name: "empty", encode: strs([]string{}), want: []byte{0x00}},
		{name: "one empty string", encode: strs([]string{""}), want: []byte{0x01, 0x00}},
		{name: "one string", encode: strs([]string{"abc"}), want: []byte{0x01, 0x03, 'a', 'b', 'c'}},
		{
			name:   "empty string between strings",
			encode: strs([]string{"a", "", "bc"}),
			want:   []byte{0x03, 0x01, 'a', 0x00, 0x02, 'b', 'c'},
		},
		{
			name:   "multibyte strings",
			encode: strs([]string{"é", "日本"}),
			want:   []byte{0x02, 0x02, 0xc3, 0xa9, 0x06, 0xe6, 0x97, 0xa5, 0xe6, 0x9c, 0xac},
		},
		{name: "two byte count", encode: strs(many), want: manyWant},
		{
			name:   "two byte string length",
			encode: strs([]string{long, "z"}),
			want:   wire([]byte{0x02, 0xc8, 0x01}, []byte(long), []byte{0x01, 'z'}),
		},
	})
}

func TestEncodeByte(t *testing.T) {
	var tests []encodeTest
	for _, c := range []byte{0x00, 0x01, 0x7f, 0x80, 0xff} {
		tests = append(tests,
			encodeTest{
				name:   fmt.Sprintf("byte %#02x", c),
				encode: func(e *Encoder) (int, error) { return e.EncodeByte(c) },
				want:   []byte{c},
			},
			// A uint8 is not a varint: values above 127 are still one byte.
			encodeTest{
				name:   fmt.Sprintf("uint8 %#02x", c),
				encode: func(e *Encoder) (int, error) { return e.EncodeUint8(c) },
				want:   []byte{c},
			},
		)
	}

	runEncodeTests(t, tests)
}

func TestEncodeBool(t *testing.T) {
	runEncodeTests(t, []encodeTest{
		{name: "true", encode: func(e *Encoder) (int, error) { return e.EncodeBool(true) }, want: []byte{0x01}},
		{name: "false", encode: func(e *Encoder) (int, error) { return e.EncodeBool(false) }, want: []byte{0x00}},
	})
}

func TestEncodeUint32(t *testing.T) {
	tests := []struct {
		n    uint32
		want []byte
	}{
		{0, []byte{0x00}},
		{1, []byte{0x01}},
		{127, []byte{0x7f}},
		{128, []byte{0x80, 0x01}},
		{300, []byte{0xac, 0x02}},
		{16383, []byte{0xff, 0x7f}},
		{16384, []byte{0x80, 0x80, 0x01}},
		{1<<28 - 1, []byte{0xff, 0xff, 0xff, 0x7f}},
		{1 << 28, []byte{0x80, 0x80, 0x80, 0x80, 0x01}},
		{math.MaxUint32, []byte{0xff, 0xff, 0xff, 0xff, 0x0f}},
	}

	cases := make([]encodeTest, 0, len(tests))
	for _, tc := range tests {
		cases = append(cases, encodeTest{
			name:   fmt.Sprintf("%d", tc.n),
			encode: func(e *Encoder) (int, error) { return e.EncodeUint32(tc.n) },
			want:   tc.want,
		})
	}

	runEncodeTests(t, cases)
}

func TestEncodeUint64(t *testing.T) {
	tests := []struct {
		n    uint64
		want []byte
	}{
		{0, []byte{0x00}},
		{1, []byte{0x01}},
		{127, []byte{0x7f}},
		{128, []byte{0x80, 0x01}},
		{300, []byte{0xac, 0x02}},
		{math.MaxUint32, []byte{0xff, 0xff, 0xff, 0xff, 0x0f}},
		{math.MaxUint32 + 1, []byte{0x80, 0x80, 0x80, 0x80, 0x10}},
		{1<<63 - 1, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}},
		{1 << 63, []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01}},
		{math.MaxUint64, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}},
	}

	cases := make([]encodeTest, 0, len(tests))
	for _, tc := range tests {
		cases = append(cases, encodeTest{
			name:   fmt.Sprintf("%d", tc.n),
			encode: func(e *Encoder) (int, error) { return e.EncodeUint64(tc.n) },
			want:   tc.want,
		})
	}

	runEncodeTests(t, cases)
}

// An int64 is zig-zag encoded so that numbers with a small magnitude are short
// whether they are positive or negative: 0, -1, 1, -2 map to 0, 1, 2, 3.
func TestEncodeInt64(t *testing.T) {
	tests := []struct {
		n    int64
		want []byte
	}{
		{0, []byte{0x00}},
		{-1, []byte{0x01}},
		{1, []byte{0x02}},
		{-2, []byte{0x03}},
		{63, []byte{0x7e}},
		{-64, []byte{0x7f}},
		{64, []byte{0x80, 0x01}},
		{-65, []byte{0x81, 0x01}},
		{math.MaxInt64, []byte{0xfe, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}},
		{math.MinInt64, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}},
	}

	cases := make([]encodeTest, 0, len(tests))
	for _, tc := range tests {
		cases = append(cases, encodeTest{
			name:   fmt.Sprintf("%d", tc.n),
			encode: func(e *Encoder) (int, error) { return e.EncodeInt64(tc.n) },
			want:   tc.want,
		})
	}

	runEncodeTests(t, cases)
}

func TestEncodeFixed(t *testing.T) {
	fixed := func(p []byte) func(*Encoder) (int, error) {
		return func(e *Encoder) (int, error) { return e.EncodeFixed(p) }
	}

	// Fixed bytes are written without a length.
	runEncodeTests(t, []encodeTest{
		{name: "nil", encode: fixed(nil), want: nil},
		{name: "empty", encode: fixed([]byte{}), want: nil},
		{name: "one byte", encode: fixed([]byte{0xab}), want: []byte{0xab}},
		{name: "slides unread data", encode: fixed(seq(20)), want: seq(20)},
		{name: "small buffer size", encode: fixed(seq(64)), want: seq(64)},
		{name: "past small buffer size", encode: fixed(seq(65)), want: seq(65)},
		{name: "large", encode: fixed(seq(4096)), want: seq(4096)},
	})
}

func TestEncodeULID(t *testing.T) {
	var (
		seqULID = ulid.ULID{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f}
		maxULID = ulid.ULID{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	)

	enc := func(u ulid.ULID) func(*Encoder) (int, error) {
		return func(e *Encoder) (int, error) { return e.EncodeULID(u) }
	}

	// A ULID is always 16 bytes, including the zero ULID.
	runEncodeTests(t, []encodeTest{
		{name: "zero", encode: enc(ulid.ULID{}), want: make([]byte, 16)},
		{name: "sequential bytes", encode: enc(seqULID), want: seq(16)},
		{name: "max", encode: enc(maxULID), want: fill(0xff, 16)},
	})
}

func TestEncodeTime(t *testing.T) {
	enc := func(ts time.Time) func(*Encoder) (int, error) {
		return func(e *Encoder) (int, error) { return e.EncodeTime(ts) }
	}

	var (
		ts   = time.Date(2026, 12, 3, 18, 7, 0, 123456789, time.UTC)
		east = time.FixedZone("east", 5*60*60)
	)

	runEncodeTests(t, []encodeTest{
		{name: "zero time", encode: enc(time.Time{}), want: []byte{0x00}},
		{name: "zero time in another location", encode: enc(time.Time{}.In(east)), want: []byte{0x00}},
		{name: "one nanosecond after epoch", encode: enc(time.Unix(0, 1)), want: []byte{0x02}},
		{name: "one nanosecond before epoch", encode: enc(time.Unix(0, -1)), want: []byte{0x01}},
		{name: "one second after epoch", encode: enc(time.Unix(1, 0)), want: []byte{0x80, 0xa8, 0xd6, 0xb9, 0x07}},
		{name: "timestamp", encode: enc(ts), want: binary.AppendVarint(nil, ts.UnixNano())},
		// The location is not encoded, only the instant in time.
		{name: "timestamp in another location", encode: enc(ts.In(east)), want: binary.AppendVarint(nil, ts.UnixNano())},
		{
			name:   "latest time",
			encode: enc(time.Unix(0, math.MaxInt64)),
			want:   []byte{0xfe, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		},
		{
			name:   "earliest time",
			encode: enc(time.Unix(0, math.MinInt64)),
			want:   []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		},
	})
}

// A timestamp must decode to the same instant that was encoded; it must not be
// silently changed into another time.
func TestEncodeTimeRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		time time.Time
	}{
		{name: "zero time", time: time.Time{}},
		{name: "now with monotonic clock", time: time.Now()},
		{name: "local time", time: time.Date(2026, 12, 3, 12, 7, 0, 1, time.Local)},
		{name: "before epoch", time: time.Date(1969, 7, 20, 20, 17, 40, 0, time.UTC)},
		{name: "one nanosecond after epoch", time: time.Unix(0, 1)},
		{name: "one nanosecond before epoch", time: time.Unix(0, -1)},
		{name: "latest time", time: time.Unix(0, math.MaxInt64)},
		{name: "earliest time", time: time.Unix(0, math.MinInt64)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := &Encoder{}
			if _, err := e.EncodeTime(tc.time); err != nil {
				t.Fatalf("could not encode time: %v", err)
			}

			got, err := NewDecoder(e.Bytes()).DecodeTime()
			if err != nil {
				t.Fatalf("could not decode time: %v", err)
			}

			if !got.Equal(tc.time) {
				t.Errorf("time changed in round trip:\nwant %s\ngot  %s", tc.time.UTC(), got)
			}

			if got.IsZero() != tc.time.IsZero() {
				t.Errorf("expected IsZero() to be %t, got %t", tc.time.IsZero(), got.IsZero())
			}
		})
	}
}

// A timestamp that would be decoded as a different time is rejected and nothing
// is written to the encoder.
func TestEncodeTimeUnrepresentable(t *testing.T) {
	east := time.FixedZone("east", 5*60*60)

	tests := []struct {
		name string
		time time.Time
	}{
		// The unix epoch is 0 nanoseconds, which is reserved for the zero time.
		{name: "unix epoch", time: time.Unix(0, 0)},
		{name: "unix epoch utc", time: time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "unix epoch in another location", time: time.Date(1970, 1, 1, 5, 0, 0, 0, east)},

		// The unix nanoseconds of times before 1678 and after 2262 overflow an
		// int64; the zero time is the only time outside of the range allowed.
		{name: "one nanosecond after latest time", time: time.Unix(0, math.MaxInt64).Add(1)},
		{name: "one nanosecond before earliest time", time: time.Unix(0, math.MinInt64).Add(-1)},
		{name: "after 2262", time: time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "before 1678", time: time.Date(1600, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "one nanosecond after zero time", time: time.Time{}.Add(1)},
		{name: "one nanosecond before zero time", time: time.Time{}.Add(-1)},
		{name: "far future", time: time.Date(292277026596, 12, 4, 15, 30, 7, 0, time.UTC)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, state := range encoderStates {
				t.Run(state.name, func(t *testing.T) {
					e, unread := state.setup()

					n, err := e.EncodeTime(tc.time)
					if !errors.Is(err, ErrUnrepresentableTime) {
						t.Errorf("expected ErrUnrepresentableTime, got %v", err)
					}

					if n != 0 {
						t.Errorf("expected no bytes to be reported, got %d", n)
					}

					if got := e.Bytes(); !bytes.Equal(got, unread) {
						t.Errorf("expected the encoder to be unchanged:\nwant %x\ngot  %x", unread, got)
					}
				})
			}
		})
	}
}

func TestEncodeStruct(t *testing.T) {
	strct := func(s Encodable) func(*Encoder) (int, error) {
		return func(e *Encoder) (int, error) { return e.EncodeStruct(s) }
	}

	var (
		nilPerson *person
		nilBlob   blob
		nilTable  table
		nilThunk  thunk
	)

	// A struct is preceded by 0x01 and a nil struct is the single byte 0x00.
	runEncodeTests(t, []encodeTest{
		{name: "nil interface", encode: strct(nil), want: []byte{0x00}},
		{name: "nil pointer", encode: strct(nilPerson), want: []byte{0x00}},
		{name: "nil slice", encode: strct(nilBlob), want: []byte{0x00}},
		{name: "nil map", encode: strct(nilTable), want: []byte{0x00}},
		{name: "nil func", encode: strct(nilThunk), want: []byte{0x00}},
		{
			name:   "pointer",
			encode: strct(&person{id: 300, name: "ada"}),
			want:   []byte{0x01, 0xac, 0x02, 0x03, 'a', 'd', 'a'},
		},
		{name: "pointer to zero value", encode: strct(&person{}), want: []byte{0x01, 0x00, 0x00}},
		{name: "value receiver", encode: strct(flag(0x2a)), want: []byte{0x01, 0x2a}},
		{name: "zero value receiver", encode: strct(flag(0)), want: []byte{0x01, 0x00}},
		// An empty slice is not a nil slice.
		{name: "empty slice", encode: strct(blob{}), want: []byte{0x01, 0x00}},
		{name: "slice", encode: strct(blob("ab")), want: []byte{0x01, 0x02, 'a', 'b'}},
		{name: "empty map", encode: strct(table{}), want: []byte{0x01, 0x00}},
		{name: "func", encode: strct(thunk(func() byte { return 0x07 })), want: []byte{0x01, 0x07}},
	})

	t.Run("encode error", func(t *testing.T) {
		// The nil marker and the bytes written before the error are reported.
		e := &Encoder{}
		n, err := e.EncodeStruct(failing{})
		if !errors.Is(err, errTestEncode) {
			t.Errorf("expected the error from Encode to be returned, got %v", err)
		}

		if n != 3 {
			t.Errorf("unexpected number of bytes reported: want 3, got %d", n)
		}
	})
}

// Every kind of value encoded into one buffer must be decoded in the same order
// by the Decoder: no value can be shorter or longer than the decoder expects.
func TestEncodeDecodeRoundTrip(t *testing.T) {
	var (
		data    = seq(300)
		str     = "héllo, world"
		strs    = []string{"alpha", "", "gamma"}
		id      = ulid.ULID{0x01, 0x93, 0x8a, 0x4c, 0x5e, 0x00, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13}
		ts      = time.Date(2026, 12, 3, 18, 7, 0, 123456789, time.UTC)
		fixed   = []byte{0xde, 0xad, 0xbe, 0xef}
		ada     = &person{id: 1 << 40, name: "ada"}
		nobody  *person
		written int
	)

	e := &Encoder{}
	steps := []func() (int, error){
		func() (int, error) { return e.Encode(data) },
		func() (int, error) { return e.Encode(nil) },
		func() (int, error) { return e.EncodeString(str) },
		func() (int, error) { return e.EncodeStringSlice(strs) },
		func() (int, error) { return e.EncodeStringSlice(nil) },
		func() (int, error) { return e.EncodeByte(0x80) },
		func() (int, error) { return e.EncodeBool(true) },
		func() (int, error) { return e.EncodeBool(false) },
		func() (int, error) { return e.EncodeUint8(255) },
		func() (int, error) { return e.EncodeUint32(math.MaxUint32) },
		func() (int, error) { return e.EncodeUint64(math.MaxUint64) },
		func() (int, error) { return e.EncodeInt64(math.MinInt64) },
		func() (int, error) { return e.EncodeFixed(fixed) },
		func() (int, error) { return e.EncodeULID(id) },
		func() (int, error) { return e.EncodeTime(ts) },
		func() (int, error) { return e.EncodeTime(time.Time{}) },
		func() (int, error) { return e.EncodeStruct(ada) },
		func() (int, error) { return e.EncodeStruct(nobody) },
		func() (int, error) { return e.EncodeUint64(42) },
	}

	for i, step := range steps {
		n, err := step()
		if err != nil {
			t.Fatalf("could not encode value %d: %v", i, err)
		}
		written += n
	}

	out := e.Bytes()
	if written != len(out) {
		t.Errorf("bytes reported do not match bytes written: reported %d, wrote %d", written, len(out))
	}

	d := NewDecoder(out)
	check := func(name string, err error, ok bool) {
		t.Helper()
		if err != nil {
			t.Fatalf("could not decode %s: %v", name, err)
		}

		if !ok {
			t.Errorf("unexpected %s decoded", name)
		}
	}

	gotData, err := d.Decode()
	check("frame", err, bytes.Equal(gotData, data))

	gotData, err = d.Decode()
	check("nil frame", err, gotData == nil)

	gotStr, err := d.DecodeString()
	check("string", err, gotStr == str)

	gotStrs, err := d.DecodeStringSlice()
	check("string slice", err, len(gotStrs) == 3 && gotStrs[0] == "alpha" && gotStrs[1] == "" && gotStrs[2] == "gamma")

	gotStrs, err = d.DecodeStringSlice()
	check("nil string slice", err, gotStrs == nil)

	gotByte, err := d.DecodeByte()
	check("byte", err, gotByte == 0x80)

	gotBool, err := d.DecodeBool()
	check("true", err, gotBool)

	gotBool, err = d.DecodeBool()
	check("false", err, !gotBool)

	gotUint8, err := d.DecodeUint8()
	check("uint8", err, gotUint8 == 255)

	gotUint32, err := d.DecodeUint32()
	check("uint32", err, gotUint32 == math.MaxUint32)

	gotUint64, err := d.DecodeUint64()
	check("uint64", err, gotUint64 == math.MaxUint64)

	gotInt64, err := d.DecodeInt64()
	check("int64", err, gotInt64 == math.MinInt64)

	gotFixed, err := d.DecodeFixed(len(fixed))
	check("fixed", err, bytes.Equal(gotFixed, fixed))

	gotULID, err := d.DecodeULID()
	check("ulid", err, gotULID == id)

	gotTime, err := d.DecodeTime()
	check("time", err, gotTime.Equal(ts))

	gotTime, err = d.DecodeTime()
	check("zero time", err, gotTime.IsZero())

	gotPerson := &person{}
	isNil, err := d.DecodeStruct(gotPerson)
	check("struct", err, !isNil && *gotPerson == *ada)

	gotPerson = &person{}
	isNil, err = d.DecodeStruct(gotPerson)
	check("nil struct", err, isNil && *gotPerson == person{})

	// The last value shows that nothing before it was misaligned.
	gotUint64, err = d.DecodeUint64()
	check("last value", err, gotUint64 == 42)

	if d.i != len(out) {
		t.Errorf("expected all %d bytes to be decoded, decoded %d", len(out), d.i)
	}
}

//===========================================================================
// Buffer Management
//===========================================================================

func TestNewEncoder(t *testing.T) {
	t.Run("nil buffer", func(t *testing.T) {
		e := NewEncoder(nil)
		if e.Len() != 0 || e.Cap() != 0 {
			t.Errorf("expected an empty encoder, got Len()=%d Cap()=%d", e.Len(), e.Cap())
		}

		if out := e.Bytes(); out != nil {
			t.Errorf("expected nil bytes from an empty encoder, got %x", out)
		}
	})

	t.Run("uses capacity of buffer", func(t *testing.T) {
		// A zero length buffer with capacity is written into without allocating.
		buf := make([]byte, 0, 128)
		e := NewEncoder(buf)

		if _, err := e.Encode(seq(100)); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		out := e.Bytes()
		if &out[0] != &buf[:1][0] {
			t.Error("expected the encoder to write into the buffer it was created with")
		}

		if e.Cap() != 128 {
			t.Errorf("expected capacity to remain 128, got %d", e.Cap())
		}
	})

	t.Run("outgrows buffer", func(t *testing.T) {
		buf := make([]byte, 0, 4)
		e := NewEncoder(buf)

		if _, err := e.Encode(seq(100)); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if want, got := wire([]byte{0x64}, seq(100)), e.Bytes(); !bytes.Equal(got, want) {
			t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
		}
	})
}

func TestEncoderBytes(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		e := &Encoder{}
		if out := e.Bytes(); out != nil {
			t.Errorf("expected nil bytes from an empty encoder, got %x", out)
		}
	})

	t.Run("returns data once", func(t *testing.T) {
		e := &Encoder{}
		e.EncodeString("abc")

		if want, got := []byte{0x03, 'a', 'b', 'c'}, e.Bytes(); !bytes.Equal(got, want) {
			t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
		}

		if out := e.Bytes(); out != nil {
			t.Errorf("expected nil bytes when there is no new data, got %x", out)
		}

		if e.Len() != 0 {
			t.Errorf("expected Len() to be 0, got %d", e.Len())
		}
	})

	t.Run("returns data since last call", func(t *testing.T) {
		// Each message is compared before the next is encoded: the bytes that
		// are returned are only valid until the encoder is written to again.
		e := &Encoder{}
		for i, msg := range []string{"first", "second message", "", strings.Repeat("third", 40), "fourth"} {
			e.EncodeString(msg)

			want := wire(binary.AppendUvarint(nil, uint64(len(msg))), []byte(msg))
			if got := e.Bytes(); !bytes.Equal(got, want) {
				t.Errorf("unexpected bytes for message %d:\nwant %x\ngot  %x", i, want, got)
			}

			checkInvariants(t, e)
		}
	})

	t.Run("recovers space when empty", func(t *testing.T) {
		e := &Encoder{}
		e.EncodeFixed(seq(40))
		e.Bytes()

		// A second call finds nothing to return and rewinds the buffer.
		if out := e.Bytes(); out != nil {
			t.Errorf("expected nil bytes when there is no new data, got %x", out)
		}

		if e.off != 0 || len(e.buf) != 0 || e.Cap() != smallBufferSize {
			t.Errorf("expected buffer to be rewound: off=%d len=%d cap=%d", e.off, len(e.buf), e.Cap())
		}
	})
}

func TestEncoderLenCap(t *testing.T) {
	e := &Encoder{}
	if e.Len() != 0 || e.Cap() != 0 {
		t.Errorf("expected an empty encoder, got Len()=%d Cap()=%d", e.Len(), e.Cap())
	}

	// Len is the unread data, not the total written.
	e.EncodeFixed(seq(10))
	if e.Len() != 10 {
		t.Errorf("expected Len() to be 10, got %d", e.Len())
	}

	e.Bytes()
	if e.Len() != 0 {
		t.Errorf("expected Len() to be 0 after Bytes(), got %d", e.Len())
	}

	e.EncodeFixed(seq(7))
	if e.Len() != 7 {
		t.Errorf("expected Len() to be 7, got %d", e.Len())
	}

	if e.Cap() != smallBufferSize {
		t.Errorf("expected Cap() to be %d, got %d", smallBufferSize, e.Cap())
	}
}

func TestEncoderReset(t *testing.T) {
	for _, state := range encoderStates {
		t.Run(state.name, func(t *testing.T) {
			e, _ := state.setup()
			capacity := e.Cap()

			e.Reset()
			if e.Len() != 0 || e.off != 0 {
				t.Errorf("expected an empty encoder after reset: Len()=%d off=%d", e.Len(), e.off)
			}

			if e.Cap() != capacity {
				t.Errorf("expected capacity %d to be retained, got %d", capacity, e.Cap())
			}

			if out := e.Bytes(); out != nil {
				t.Errorf("expected unread data to be discarded, got %x", out)
			}

			// The encoder is usable after it has been reset.
			e.EncodeString("abc")
			if want, got := []byte{0x03, 'a', 'b', 'c'}, e.Bytes(); !bytes.Equal(got, want) {
				t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
			}
		})
	}
}

func TestEncoderGrow(t *testing.T) {
	t.Run("negative", func(t *testing.T) {
		e := &Encoder{}
		if r := catch(func() { e.Grow(-1) }); r != ErrGrowNegative {
			t.Errorf("expected panic with ErrGrowNegative, got %v", r)
		}
	})

	t.Run("too large", func(t *testing.T) {
		for _, state := range encoderStates {
			t.Run(state.name, func(t *testing.T) {
				e, _ := state.setup()
				if r := catch(func() { e.Grow(maxInt) }); r != ErrTooLarge {
					t.Errorf("expected panic with ErrTooLarge, got %v", r)
				}
			})
		}
	})

	t.Run("zero does not allocate", func(t *testing.T) {
		e := &Encoder{}
		e.Grow(0)
		if e.Cap() != 0 {
			t.Errorf("expected no buffer to be allocated, got capacity %d", e.Cap())
		}
	})

	// Growing guarantees space for n more bytes without changing what has
	// been written: the n bytes can then be written without reallocation.
	for _, n := range []int{0, 1, 14, 15, 22, 23, 64, 65, 1000, 1 << 16} {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			for _, state := range encoderStates {
				t.Run(state.name, func(t *testing.T) {
					e, unread := state.setup()

					e.Grow(n)
					checkInvariants(t, e)

					if e.Len() != len(unread) {
						t.Errorf("expected Len() to remain %d, got %d", len(unread), e.Len())
					}

					if spare := e.Cap() - len(e.buf); spare < n {
						t.Fatalf("expected space for %d bytes, got %d", n, spare)
					}

					capacity := e.Cap()
					e.EncodeFixed(seq(n))
					if e.Cap() != capacity {
						t.Errorf("expected no reallocation after Grow(%d): capacity went from %d to %d", n, capacity, e.Cap())
					}

					if want, got := wire(unread, seq(n)), e.Bytes(); !bytes.Equal(got, want) {
						t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
					}
				})
			}
		})
	}
}

// Grow is documented to be called with an Encodable.Size() "to ensure the entire
// encodable can be written without additional allocations" and this is how
// Marshal uses it. When Size() is exact, the encodable must fit in the buffer
// that Grow prepared.
func TestEncoderGrowSize(t *testing.T) {
	// The lengths of name make encodings that are a little under and exactly
	// the size of the buffers that the runtime allocates (64, 1024, 4096 ...).
	for _, n := range []int{0, 16, 40, 61, 62, 100, 500, 1021, 1500, 4093, 65532} {
		msg := &person{id: 7, name: strings.Repeat("n", n)}

		t.Run(fmt.Sprintf("size=%d", msg.Size()), func(t *testing.T) {
			e := &Encoder{}
			e.Grow(msg.Size())
			capacity := e.Cap()

			written, err := msg.Encode(e)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if written != msg.Size() {
				t.Fatalf("expected Size() to be exact: wrote %d bytes, size is %d", written, msg.Size())
			}

			if e.Cap() != capacity {
				t.Errorf(
					"buffer reallocated after Grow(Size()): %d bytes did not fit in capacity %d, grew to %d",
					msg.Size(), capacity, e.Cap(),
				)
			}
		})
	}
}

// White box tests for each of the ways the buffer makes room for more data.
func TestEncoderGrowth(t *testing.T) {
	// Returns the address of the start of the buffer to detect reallocation.
	array := func(e *Encoder) *byte {
		return &e.buf[:1][0]
	}

	t.Run("small buffer", func(t *testing.T) {
		// The first write allocates a minimum size buffer.
		e := &Encoder{}
		e.EncodeByte(0x01)

		if e.Cap() != smallBufferSize {
			t.Errorf("expected capacity %d, got %d", smallBufferSize, e.Cap())
		}
	})

	t.Run("reslice", func(t *testing.T) {
		// Writes that fit in the spare capacity do not reallocate.
		e := &Encoder{}
		e.EncodeByte(0x01)
		before := array(e)

		for range 5 {
			e.EncodeFixed(seq(10))
		}

		if array(e) != before || e.Cap() != smallBufferSize {
			t.Error("expected writes within capacity to not reallocate")
		}

		if want, got := wire([]byte{0x01}, seq(10), seq(10), seq(10), seq(10), seq(10)), e.Bytes(); !bytes.Equal(got, want) {
			t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
		}
	})

	t.Run("rewind", func(t *testing.T) {
		// When everything has been read and the next write does not fit after
		// the consumed data, the buffer is reused from the beginning.
		e := &Encoder{}
		e.EncodeFixed(fill(0xaa, 40))
		e.Bytes()
		before := array(e)

		e.EncodeFixed(fill(0xbb, 30))

		if array(e) != before || e.Cap() != smallBufferSize {
			t.Error("expected the consumed buffer to be reused without reallocation")
		}

		if e.off != 0 {
			t.Errorf("expected the read offset to be rewound, got %d", e.off)
		}

		if want, got := fill(0xbb, 30), e.Bytes(); !bytes.Equal(got, want) {
			t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
		}
	})

	t.Run("slide", func(t *testing.T) {
		// When more than half of the buffer has been consumed and the unread
		// data and the new data fit in half of the capacity, the unread data is
		// moved to the beginning of the buffer instead of reallocating.
		//
		// 40 of 64 bytes are consumed and 10 are unread, which leaves 14 spare:
		// a 20 byte write does not fit after the unread data, but 10+20 bytes
		// fit in 32, half of the capacity.
		e := &Encoder{}
		e.EncodeFixed(fill(0xaa, 40))
		e.Bytes()
		e.EncodeFixed(fill(0xbb, 10))
		before := array(e)

		if n, err := e.EncodeFixed(fill(0xcc, 20)); err != nil || n != 20 {
			t.Fatalf("expected 20 bytes to be written without error, got n=%d err=%v", n, err)
		}

		if array(e) != before || e.Cap() != smallBufferSize {
			t.Error("expected unread data to slide down without reallocation")
		}

		if e.off != 0 || e.Len() != 30 {
			t.Errorf("expected 30 unread bytes from offset 0, got Len()=%d off=%d", e.Len(), e.off)
		}

		if want, got := wire(fill(0xbb, 10), fill(0xcc, 20)), e.Bytes(); !bytes.Equal(got, want) {
			t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
		}
	})

	t.Run("reallocate", func(t *testing.T) {
		// Unread data is copied to the new buffer and consumed data is not.
		e := &Encoder{}
		e.EncodeFixed(fill(0xaa, 40))
		e.Bytes()
		e.EncodeFixed(fill(0xbb, 20))
		before := array(e)

		e.EncodeFixed(fill(0xcc, 500))

		if array(e) == before {
			t.Error("expected the buffer to be reallocated")
		}

		if e.off != 0 || e.Len() != 520 {
			t.Errorf("expected 520 unread bytes from offset 0, got Len()=%d off=%d", e.Len(), e.off)
		}

		if want, got := wire(fill(0xbb, 20), fill(0xcc, 500)), e.Bytes(); !bytes.Equal(got, want) {
			t.Errorf("unexpected bytes written:\nwant %x\ngot  %x", want, got)
		}
	})

	t.Run("reuse does not allocate", func(t *testing.T) {
		// Once the buffer is as large as the largest message, encoding and
		// reading messages repeatedly does not allocate.
		e := &Encoder{}
		msg := &person{id: 1 << 40, name: strings.Repeat("n", 200)}

		encode := func() {
			if _, err := e.EncodeStruct(msg); err != nil {
				t.Fatal(err)
			}

			if out := e.Bytes(); len(out) != msg.Size()+1 {
				t.Fatalf("expected %d bytes, got %d", msg.Size()+1, len(out))
			}
		}

		encode()
		if allocs := testing.AllocsPerRun(100, encode); allocs != 0 {
			t.Errorf("expected no allocations when the encoder is reused, got %v", allocs)
		}
	})
}

// Compares the encoder to a model that appends to a slice for a sequence of
// operations. Each operation is two bytes: the operation and its argument.
func checkOperations(t *testing.T, ops []byte) {
	t.Helper()

	var (
		e    = &Encoder{}
		want []byte
	)

	for i := 0; i+1 < len(ops); i += 2 {
		var (
			n, before = 0, len(want)
			err       error
			arg       = ops[i+1]
			read      bool
		)

		switch ops[i] % 13 {
		case 0:
			p := seq(int(arg) * 8)
			n, err = e.Encode(p)
			want = append(binary.AppendUvarint(want, uint64(len(p))), p...)
		case 1:
			s := strings.Repeat("s", int(arg))
			n, err = e.EncodeString(s)
			want = append(binary.AppendUvarint(want, uint64(len(s))), s...)
		case 2:
			n, err = e.EncodeByte(arg)
			want = append(want, arg)
		case 3:
			n, err = e.EncodeBool(arg&1 == 1)
			want = append(want, arg&1)
		case 4:
			v := uint32(arg) << (arg % 25)
			n, err = e.EncodeUint32(v)
			want = binary.AppendUvarint(want, uint64(v))
		case 5:
			v := uint64(arg) << (arg % 57)
			n, err = e.EncodeUint64(v)
			want = binary.AppendUvarint(want, v)
		case 6:
			v := (int64(arg) - 128) << (arg % 56)
			n, err = e.EncodeInt64(v)
			want = binary.AppendVarint(want, v)
		case 7:
			p := seq(int(arg))
			n, err = e.EncodeFixed(p)
			want = append(want, p...)
		case 8:
			strs := make([]string, arg%5)
			want = binary.AppendUvarint(want, uint64(len(strs)))
			for j := range strs {
				strs[j] = strings.Repeat("t", int(arg)%40+j)
				want = append(binary.AppendUvarint(want, uint64(len(strs[j]))), strs[j]...)
			}
			n, err = e.EncodeStringSlice(strs)
		case 9:
			msg := &person{id: uint64(arg) << 20, name: strings.Repeat("p", int(arg)/4)}
			n, err = e.EncodeStruct(msg)
			want = append(want, 0x01)
			want = binary.AppendUvarint(want, msg.id)
			want = append(binary.AppendUvarint(want, uint64(len(msg.name))), msg.name...)
		case 10:
			read = true
			if got := e.Bytes(); !bytes.Equal(got, want) {
				t.Fatalf("operation %d: unexpected bytes read:\nwant %x\ngot  %x", i/2, want, got)
			}
			want = want[:0]
		case 11:
			e.Grow(int(arg) * 4)
			if spare := e.Cap() - len(e.buf); spare < int(arg)*4 {
				t.Fatalf("operation %d: expected space for %d bytes, got %d", i/2, int(arg)*4, spare)
			}
		case 12:
			read = true
			e.Reset()
			want = want[:0]
		}

		if err != nil {
			t.Fatalf("operation %d: unexpected error: %v", i/2, err)
		}

		if !read && n != len(want)-before {
			t.Fatalf("operation %d: unexpected number of bytes reported: want %d, got %d", i/2, len(want)-before, n)
		}

		// The unread data must match the model after every operation.
		checkInvariants(t, e)
		if e.Len() != len(want) {
			t.Fatalf("operation %d: unexpected Len(): want %d, got %d", i/2, len(want), e.Len())
		}

		if got := e.buf[e.off:]; !bytes.Equal(got, want) {
			t.Fatalf("operation %d: unread data is corrupt:\nwant %x\ngot  %x", i/2, want, got)
		}
	}
}

func TestEncoderOperations(t *testing.T) {
	// The sequences are random but the same in every run of the test.
	rng := rand.New(rand.NewPCG(0x6c616e69, 0x72616674))

	for i := range 2000 {
		ops := make([]byte, 2*(1+rng.IntN(100)))
		for j := range ops {
			ops[j] = byte(rng.UintN(256))
		}

		// Half of the sequences have small arguments to keep the encoder in
		// the small buffer, where it rewinds and slides instead of reallocating.
		if i%2 == 0 {
			for j := 1; j < len(ops); j += 2 {
				ops[j] %= 24
			}
		}

		checkOperations(t, ops)
	}
}

func FuzzEncoder(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{7, 40, 10, 0, 7, 10, 7, 20, 10, 0})          // slide
	f.Add([]byte{7, 40, 10, 0, 7, 30, 10, 0})                 // rewind
	f.Add([]byte{0, 255, 10, 0, 0, 1, 12, 0, 5, 200, 10, 0})  // reallocate, read, reset
	f.Add([]byte{11, 255, 0, 100, 9, 77, 8, 44, 6, 3, 10, 0}) // grow then encode
	f.Add([]byte{1, 3, 2, 9, 3, 1, 4, 250, 5, 250, 6, 0, 10, 0, 10, 0})

	f.Fuzz(func(t *testing.T, ops []byte) {
		checkOperations(t, ops)
	})
}

//===========================================================================
// Benchmarks
//===========================================================================

// Throughput of each encoding method writing into a reused encoder that is
// already large enough, so that buffer growth is excluded.
func BenchmarkEncode(b *testing.B) {
	for _, size := range []int{16, 1024, 65536} {
		b.Run(fmt.Sprintf("frame/size=%d", size), func(b *testing.B) {
			data := seq(size)
			e := NewEncoder(make([]byte, 0, size+binary.MaxVarintLen64))

			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				e.Reset()
				e.Encode(data)
			}
		})
	}

	b.Run("string/size=1024", func(b *testing.B) {
		str := strings.Repeat("s", 1024)
		e := NewEncoder(make([]byte, 0, 2048))

		b.SetBytes(1024)
		b.ReportAllocs()
		for b.Loop() {
			e.Reset()
			e.EncodeString(str)
		}
	})

	b.Run("strings/count=16", func(b *testing.B) {
		strs := make([]string, 16)
		for i := range strs {
			strs[i] = strings.Repeat("s", 48)
		}
		e := NewEncoder(make([]byte, 0, 2048))

		b.ReportAllocs()
		for b.Loop() {
			e.Reset()
			e.EncodeStringSlice(strs)
		}
	})

	b.Run("uint64", func(b *testing.B) {
		e := NewEncoder(make([]byte, 0, 64))

		b.ReportAllocs()
		for b.Loop() {
			e.Reset()
			e.EncodeUint64(1 << 40)
		}
	})

	b.Run("time", func(b *testing.B) {
		ts := time.Date(2026, 12, 3, 18, 7, 0, 123456789, time.UTC)
		e := NewEncoder(make([]byte, 0, 64))

		b.ReportAllocs()
		for b.Loop() {
			e.Reset()
			e.EncodeTime(ts)
		}
	})

	b.Run("ulid", func(b *testing.B) {
		id := ulid.ULID{0x01, 0x93, 0x8a, 0x4c, 0x5e, 0x00, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13}
		e := NewEncoder(make([]byte, 0, 64))

		b.ReportAllocs()
		for b.Loop() {
			e.Reset()
			e.EncodeULID(id)
		}
	})
}

// EncodeStruct compared to writing the nil marker and encoding the struct
// directly, which shows the cost of the nil check made with reflection.
func BenchmarkEncodeStruct(b *testing.B) {
	var (
		msg           = &person{id: 1 << 40, name: "ada lovelace"}
		s   Encodable = msg
		e             = NewEncoder(make([]byte, 0, 64))
	)

	b.Run("struct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			e.Reset()
			e.EncodeStruct(s)
		}
	})

	b.Run("direct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			e.Reset()
			e.EncodeBool(true)
			s.Encode(e)
		}
	})
}

// Marshal a message whose Size() is exact. The sizes are in pairs: the first
// has slack in the buffer the runtime allocates and the second fills it, which
// requires a reallocation if the encoder reserves more space than it writes.
func BenchmarkMarshal(b *testing.B) {
	for _, n := range []int{500, 1021, 4000, 4093, 60000, 65532} {
		msg := &person{id: 7, name: strings.Repeat("n", n)}

		b.Run(fmt.Sprintf("size=%d", msg.Size()), func(b *testing.B) {
			b.SetBytes(int64(msg.Size()))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Marshal(msg); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Encode many small values into a new encoder that has not been grown first,
// which measures how the buffer grows as it is written to.
func BenchmarkEncoderGrowth(b *testing.B) {
	for _, n := range []int{100, 10_000, 1_000_000} {
		b.Run(fmt.Sprintf("values=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				e := &Encoder{}
				for i := range n {
					e.EncodeUint64(uint64(i))
				}
			}
		})
	}
}
