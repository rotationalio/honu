package lani

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"go.rtnl.ai/ulid"
)

//===========================================================================
// Test Helpers
//===========================================================================

var errTestDecode = errors.New("test decode failure")

// Keeps the fixed bytes that are decoded while their allocations are counted.
var fixedSink []byte

// Keeps the struct whose array fixed bytes are decoded into on the heap while
// the allocations are counted.
var fixedRecord any

// rejecting is a Decodable that reads a byte and then fails.
type rejecting struct{}

func (rejecting) Decode(d *Decoder) error {
	d.DecodeByte()
	return errTestDecode
}

// The positions that a decoder can be at when a value is decoded. Every decoding
// test runs at each of them because a value is decoded relative to the index of
// the decoder: once part of the data has been decoded, the bytes that remain are
// fewer than the bytes of the data.
var decoderStates = []struct {
	name    string
	decoded []byte
}{
	{name: "start of data"},
	{name: "after decoded data", decoded: []byte{0xa0, 0xa1, 0xa2}},
}

// The number of bytes read is not checked by a test that reads this many: where
// the decoder is after an error that is found part of the way through a value,
// such as a string slice without its last string, is not specified.
const unspecified = -1

// A value that must be decoded from the start of the data with the number of
// bytes that must be read to decode it, or the error that must be returned.
type decodeTest[T any] struct {
	name string
	data []byte
	want T
	read int
	err  error
}

// Runs each decode test at every decoder position and checks the value decoded,
// the error, the number of bytes read and that the data is not modified. The
// value that is returned with an error must be the zero value.
func runDecodeTests[T any](t *testing.T, decode func(*Decoder) (T, error), tests []decodeTest[T]) {
	t.Helper()

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, state := range decoderStates {
				t.Run(state.name, func(t *testing.T) {
					// The capacity is limited to the data so that reading past the
					// end of it panics instead of reading bytes that are not part
					// of it.
					var (
						orig  = wire(state.decoded, tc.data)
						data  = slices.Clip(bytes.Clone(orig))
						start = len(state.decoded)
						d     = NewDecoder(data)
						got   T
						err   error
					)

					d.i = start
					if r := catch(func() { got, err = decode(d) }); r != nil {
						t.Fatalf("unexpected panic: %v", r)
					}

					if !errors.Is(err, tc.err) {
						t.Errorf("unexpected error: want %v, got %v", tc.err, err)
					}

					if !reflect.DeepEqual(got, tc.want) {
						t.Errorf("unexpected value decoded:\nwant %#v\ngot  %#v", tc.want, got)
					}

					if read := d.i - start; tc.read != unspecified && read != tc.read {
						t.Errorf("unexpected number of bytes read: want %d, got %d", tc.read, read)
					}

					if d.i < start || d.i > len(data) {
						t.Errorf("decoder index %d is outside of the data that remained: %d to %d", d.i, start, len(data))
					}

					if !bytes.Equal(data, orig) {
						t.Errorf("data was modified by decoding:\nwant %x\ngot  %x", orig, data)
					}
				})
			}
		})
	}
}

//===========================================================================
// Wire Format
//
// The data in these tests is written out by hand wherever it is practical so
// that it is independent of the encoder.
//===========================================================================

// A frame is the uvarint of its length and then that many bytes. A frame without
// bytes is decoded as nil, which is what a nil and an empty frame are encoded as.
// Nothing is read when there is an error, not even the length of a frame that is
// longer than the data.
func TestDecode(t *testing.T) {
	runDecodeTests(t, (*Decoder).Decode, []decodeTest[[]byte]{
		{name: "no bytes", data: []byte{0x00}, read: 1},
		{name: "no bytes followed by data", data: []byte{0x00, 0x01, 0xff}, read: 1},
		{name: "one byte", data: []byte{0x01, 0xab}, want: []byte{0xab}, read: 2},
		{name: "zero byte", data: []byte{0x01, 0x00}, want: []byte{0x00}, read: 2},
		{name: "followed by data", data: []byte{0x02, 'a', 'b', 'c'}, want: []byte("ab"), read: 3},
		{name: "bytes of an unterminated varint", data: []byte{0x02, 0x80, 0x80}, want: []byte{0x80, 0x80}, read: 3},
		{name: "longest with a one byte length", data: wire([]byte{0x7f}, seq(127)), want: seq(127), read: 128},
		{name: "shortest with a two byte length", data: wire([]byte{0x80, 0x01}, seq(128)), want: seq(128), read: 130},
		{name: "300 bytes", data: wire([]byte{0xac, 0x02}, seq(300)), want: seq(300), read: 302},
		{name: "three byte length", data: wire([]byte{0x80, 0x80, 0x04}, seq(1<<16)), want: seq(1 << 16), read: 3 + 1<<16},

		{name: "no data", err: io.EOF},
		{name: "unterminated length", data: []byte{0x80}, err: ErrNoLength},
		{name: "unterminated length of ten bytes", data: fill(0x80, 10), err: ErrNoLength},
		{name: "length of eleven bytes", data: wire(fill(0x80, 10), []byte{0x01}), err: ErrNoLength},
		{name: "length over 64 bits", data: wire(fill(0xff, 9), []byte{0x02}), err: ErrNoLength},
		{name: "length without bytes", data: []byte{0x01}, err: io.ErrUnexpectedEOF},
		{name: "one byte short", data: []byte{0x03, 'a', 'b'}, err: io.ErrUnexpectedEOF},
		{name: "length of max uint64", data: wire(fill(0xff, 9), []byte{0x01}, seq(32)), err: io.ErrUnexpectedEOF},
	})

	// The frame is a copy of the data: neither can be modified by writing to the
	// other, and appending to the frame does not overwrite the data after it.
	t.Run("copy", func(t *testing.T) {
		data := []byte{0x03, 'a', 'b', 'c', 0x7f}
		d := NewDecoder(data)

		frame, err := d.Decode()
		if err != nil {
			t.Fatalf("could not decode frame: %v", err)
		}

		data[1] = 'x'
		if string(frame) != "abc" {
			t.Errorf("frame was modified by writing to the data: got %q", frame)
		}

		frame[1] = 'y'
		frame = append(frame, 0xee)
		if want := []byte{0x03, 'x', 'b', 'c', 0x7f}; !bytes.Equal(data, want) {
			t.Errorf("data was modified by writing to the frame %q:\nwant %x\ngot  %x", frame, want, data)
		}

		if c, err := d.DecodeByte(); err != nil || c != 0x7f {
			t.Errorf("unexpected byte decoded after the frame: want 0x7f, got %#x (%v)", c, err)
		}
	})
}

// A string is a frame whose length is in bytes and whose bytes are returned as
// they are: they are not validated or replaced when they are not UTF-8. Nothing
// is read when there is an error.
func TestDecodeString(t *testing.T) {
	runDecodeTests(t, (*Decoder).DecodeString, []decodeTest[string]{
		{name: "empty", data: []byte{0x00}, read: 1},
		{name: "empty followed by data", data: []byte{0x00, 0x01, 'a'}, read: 1},
		{name: "ascii", data: []byte{0x03, 'a', 'd', 'a'}, want: "ada", read: 4},
		{name: "multi-byte characters", data: []byte{0x06, 'h', 0xc3, 0xa9, 'l', 'l', 'o'}, want: "héllo", read: 7},
		{name: "followed by data", data: []byte{0x02, 'a', 'b', 'c'}, want: "ab", read: 3},
		{name: "zero byte", data: []byte{0x03, 'a', 0x00, 'b'}, want: "a\x00b", read: 4},
		{name: "invalid utf-8", data: []byte{0x03, 0xff, 0xc3, 0x28}, want: "\xff\xc3\x28", read: 4},
		{name: "two byte length", data: wire([]byte{0x80, 0x01}, fill('s', 128)), want: strings.Repeat("s", 128), read: 130},

		{name: "no data", err: io.EOF},
		{name: "unterminated length", data: []byte{0x80}, err: ErrNoLength},
		{name: "length over 64 bits", data: wire(fill(0xff, 9), []byte{0x02}), err: ErrNoLength},
		{name: "length without bytes", data: []byte{0x01}, err: io.ErrUnexpectedEOF},
		{name: "one byte short", data: []byte{0x03, 'a', 'b'}, err: io.ErrUnexpectedEOF},
		{name: "length of max uint64", data: wire(fill(0xff, 9), []byte{0x01}, seq(32)), err: io.ErrUnexpectedEOF},
	})

	// The bytes of a string are copied once, into the string itself.
	t.Run("allocations", func(t *testing.T) {
		d := NewDecoder(wire([]byte{0x80, 0x08}, fill('s', 1024)))
		if allocs := testing.AllocsPerRun(100, func() { d.i = 0; d.DecodeString() }); allocs > 1 {
			t.Errorf("expected one allocation to decode a string, got %v", allocs)
		}
	})
}

// A string slice is the uvarint of the number of strings and then a frame for
// each of them. A slice without strings is decoded as nil, which is what a nil
// and an empty slice are encoded as; no strings are returned with an error.
// Nothing is read when the count is an error, but the strings before a string
// that is an error have been read.
func TestDecodeStringSlice(t *testing.T) {
	runDecodeTests(t, (*Decoder).DecodeStringSlice, []decodeTest[[]string]{
		{name: "no strings", data: []byte{0x00}, read: 1},
		{name: "no strings followed by data", data: []byte{0x00, 0x01, 'a'}, read: 1},
		{name: "one string", data: []byte{0x01, 0x01, 'a'}, want: []string{"a"}, read: 3},
		{name: "one empty string", data: []byte{0x01, 0x00}, want: []string{""}, read: 2},
		{name: "strings", data: []byte{0x03, 0x01, 'a', 0x00, 0x02, 'b', 'c'}, want: []string{"a", "", "bc"}, read: 7},
		{name: "followed by data", data: []byte{0x01, 0x01, 'a', 0x01, 'b'}, want: []string{"a"}, read: 3},
		{name: "two byte count", data: wire([]byte{0x82, 0x01}, fill(0x00, 130)), want: make([]string, 130), read: 132},
		{
			name: "two byte length",
			data: wire([]byte{0x02, 0x80, 0x01}, fill('s', 128), []byte{0x01, 't'}),
			want: []string{strings.Repeat("s", 128), "t"},
			read: 133,
		},

		{name: "no data", err: io.EOF},
		{name: "unterminated count", data: []byte{0x80}, err: ErrNoLength},
		{name: "count over 64 bits", data: wire(fill(0xff, 9), []byte{0x02}), err: ErrNoLength},
		{name: "count without strings", data: []byte{0x01}, err: io.ErrUnexpectedEOF},
		{name: "more strings than bytes", data: []byte{0x03, 0x00, 0x00}, err: io.ErrUnexpectedEOF},
		{name: "count of max uint64", data: wire(fill(0xff, 9), []byte{0x01}, seq(32)), err: io.ErrUnexpectedEOF},
		{name: "without its last string", data: []byte{0x02, 0x01, 'a'}, read: unspecified, err: io.EOF},
		{name: "string one byte short", data: []byte{0x02, 0x01, 'a', 0x02, 'b'}, read: unspecified, err: io.ErrUnexpectedEOF},
		{name: "string with an unterminated length", data: []byte{0x02, 0x01, 'a', 0x80}, read: unspecified, err: ErrNoLength},
	})

	// One allocation for the slice and one for each of its strings.
	t.Run("allocations", func(t *testing.T) {
		data := []byte{16}
		for range 16 {
			data = append(append(data, 48), fill('s', 48)...)
		}

		d := NewDecoder(data)
		if allocs := testing.AllocsPerRun(100, func() { d.i = 0; d.DecodeStringSlice() }); allocs > 17 {
			t.Errorf("expected 17 allocations to decode 16 strings, got %v", allocs)
		}
	})
}

// A byte and a uint8 are a single byte that is not a varint: a byte with its
// high bit set is not continued by the byte after it.
func TestDecodeByte(t *testing.T) {
	tests := []decodeTest[byte]{
		{name: "zero", data: []byte{0x00}, want: 0x00, read: 1},
		{name: "one", data: []byte{0x01}, want: 0x01, read: 1},
		{name: "largest of seven bits", data: []byte{0x7f}, want: 0x7f, read: 1},
		{name: "high bit", data: []byte{0x80}, want: 0x80, read: 1},
		{name: "high bit followed by data", data: []byte{0x80, 0x01}, want: 0x80, read: 1},
		{name: "largest", data: []byte{0xff}, want: 0xff, read: 1},
		{name: "followed by data", data: []byte{0x2a, 0x2b}, want: 0x2a, read: 1},
		{name: "no data", err: io.EOF},
	}

	t.Run("byte", func(t *testing.T) { runDecodeTests(t, (*Decoder).DecodeByte, tests) })
	t.Run("uint8", func(t *testing.T) { runDecodeTests(t, (*Decoder).DecodeUint8, tests) })
}

// A bool is a single byte that is 0 or 1: any other byte is an error and is not
// true.
func TestDecodeBool(t *testing.T) {
	runDecodeTests(t, (*Decoder).DecodeBool, []decodeTest[bool]{
		{name: "false", data: []byte{0x00}, want: false, read: 1},
		{name: "true", data: []byte{0x01}, want: true, read: 1},
		{name: "false followed by data", data: []byte{0x00, 0x01}, want: false, read: 1},
		{name: "true followed by data", data: []byte{0x01, 0x00}, want: true, read: 1},

		{name: "two", data: []byte{0x02}, read: unspecified, err: ErrParseBoolean},
		{name: "low bit clear", data: []byte{0xfe}, read: unspecified, err: ErrParseBoolean},
		{name: "low bit set", data: []byte{0x81}, read: unspecified, err: ErrParseBoolean},
		{name: "all bits set", data: []byte{0xff}, read: unspecified, err: ErrParseBoolean},
		{name: "no data", err: io.EOF},
	})
}

// A uint32 is a uvarint of at most five bytes, which can hold up to 35 bits: a
// value that does not fit into 32 bits must be an error instead of being
// truncated into a different number. Nothing is read when there is an error.
func TestDecodeUint32(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want uint32
		read int
		err  error
	}{
		{"zero", []byte{0x00}, 0, 1, nil},
		{"one byte", []byte{0x7f}, 127, 1, nil},
		{"two bytes", []byte{0xac, 0x02}, 300, 2, nil},
		{"followed by data", []byte{0xac, 0x02, 0xff, 0xff}, 300, 2, nil},
		{"largest of four bytes", []byte{0xff, 0xff, 0xff, 0x7f}, 1<<28 - 1, 4, nil},
		{"smallest of five bytes", []byte{0x80, 0x80, 0x80, 0x80, 0x01}, 1 << 28, 5, nil},
		{"max uint32", []byte{0xff, 0xff, 0xff, 0xff, 0x0f}, math.MaxUint32, 5, nil},
		{"max uint32 followed by data", []byte{0xff, 0xff, 0xff, 0xff, 0x0f, 0x01}, math.MaxUint32, 5, nil},

		// One more than the max uint32 would be truncated to 0 and the next
		// number to 1.
		{"33 bits", []byte{0x80, 0x80, 0x80, 0x80, 0x10}, 0, 0, ErrParseVarInt},
		{"33 bits with low bit", []byte{0x81, 0x80, 0x80, 0x80, 0x10}, 0, 0, ErrParseVarInt},
		{"34 bits", []byte{0x80, 0x80, 0x80, 0x80, 0x20}, 0, 0, ErrParseVarInt},
		{"35 bits", []byte{0xff, 0xff, 0xff, 0xff, 0x7f}, 0, 0, ErrParseVarInt},
		{"six bytes", []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x01}, 0, 0, ErrParseVarInt},
		{"unterminated", []byte{0xff, 0xff}, 0, 0, ErrParseVarInt},
		{"no data", nil, 0, 0, io.EOF},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDecoder(tc.data)

			got, err := d.DecodeUint32()
			if !errors.Is(err, tc.err) {
				t.Errorf("unexpected error: want %v, got %v", tc.err, err)
			}

			if got != tc.want {
				t.Errorf("unexpected uint32 decoded: want %d, got %d", tc.want, got)
			}

			if d.i != tc.read {
				t.Errorf("unexpected number of bytes read: want %d, got %d", tc.read, d.i)
			}
		})
	}
}

// A uint64 is a uvarint of at most ten bytes, the last of which holds only the
// highest bit: a value that does not fit into 64 bits must be an error. Nothing
// is read when there is an error.
func TestDecodeUint64(t *testing.T) {
	runDecodeTests(t, (*Decoder).DecodeUint64, []decodeTest[uint64]{
		{name: "zero", data: []byte{0x00}, want: 0, read: 1},
		{name: "one", data: []byte{0x01}, want: 1, read: 1},
		{name: "largest of one byte", data: []byte{0x7f}, want: 127, read: 1},
		{name: "smallest of two bytes", data: []byte{0x80, 0x01}, want: 128, read: 2},
		{name: "two bytes", data: []byte{0xac, 0x02}, want: 300, read: 2},
		{name: "followed by data", data: []byte{0xac, 0x02, 0xff, 0xff}, want: 300, read: 2},
		{name: "max uint32", data: []byte{0xff, 0xff, 0xff, 0xff, 0x0f}, want: math.MaxUint32, read: 5},
		{name: "33 bits", data: []byte{0x80, 0x80, 0x80, 0x80, 0x10}, want: 1 << 32, read: 5},
		{name: "largest of nine bytes", data: wire(fill(0xff, 8), []byte{0x7f}), want: math.MaxInt64, read: 9},
		{name: "smallest of ten bytes", data: wire(fill(0x80, 9), []byte{0x01}), want: 1 << 63, read: 10},
		{name: "max uint64", data: wire(fill(0xff, 9), []byte{0x01}), want: math.MaxUint64, read: 10},
		{name: "max uint64 followed by data", data: wire(fill(0xff, 9), []byte{0x01, 0x01}), want: math.MaxUint64, read: 10},

		// One more than the max uint64 would be truncated to 0.
		{name: "65 bits", data: wire(fill(0x80, 9), []byte{0x02}), err: ErrParseVarInt},
		{name: "70 bits", data: wire(fill(0xff, 9), []byte{0x7f}), err: ErrParseVarInt},
		{name: "eleven bytes", data: wire(fill(0x80, 10), []byte{0x01}), err: ErrParseVarInt},
		{name: "unterminated", data: []byte{0xff, 0xff}, err: ErrParseVarInt},
		{name: "unterminated of ten bytes", data: fill(0x80, 10), err: ErrParseVarInt},
		{name: "no data", err: io.EOF},
	})
}

// An int64 is the uvarint of its zig-zag encoding, in which the lowest bit is
// the sign: 0, -1, 1, -2 and so on are encoded as 0, 1, 2, 3. Nothing is read
// when there is an error.
func TestDecodeInt64(t *testing.T) {
	runDecodeTests(t, (*Decoder).DecodeInt64, []decodeTest[int64]{
		{name: "zero", data: []byte{0x00}, want: 0, read: 1},
		{name: "minus one", data: []byte{0x01}, want: -1, read: 1},
		{name: "one", data: []byte{0x02}, want: 1, read: 1},
		{name: "minus two", data: []byte{0x03}, want: -2, read: 1},
		{name: "largest of one byte", data: []byte{0x7e}, want: 63, read: 1},
		{name: "smallest of one byte", data: []byte{0x7f}, want: -64, read: 1},
		{name: "positive of two bytes", data: []byte{0x80, 0x01}, want: 64, read: 2},
		{name: "negative of two bytes", data: []byte{0x81, 0x01}, want: -65, read: 2},
		{name: "300", data: []byte{0xd8, 0x04}, want: 300, read: 2},
		{name: "minus 300", data: []byte{0xd7, 0x04}, want: -300, read: 2},
		{name: "followed by data", data: []byte{0xd8, 0x04, 0xff, 0xff}, want: 300, read: 2},
		{name: "max int64", data: wire([]byte{0xfe}, fill(0xff, 8), []byte{0x01}), want: math.MaxInt64, read: 10},
		{name: "min int64", data: wire(fill(0xff, 9), []byte{0x01}), want: math.MinInt64, read: 10},
		{name: "min int64 followed by data", data: wire(fill(0xff, 9), []byte{0x01, 0x01}), want: math.MinInt64, read: 10},

		{name: "65 bits", data: wire(fill(0x80, 9), []byte{0x02}), err: ErrParseVarInt},
		{name: "eleven bytes", data: wire(fill(0x80, 10), []byte{0x01}), err: ErrParseVarInt},
		{name: "unterminated", data: []byte{0xff, 0xff, 0xff}, err: ErrParseVarInt},
		{name: "no data", err: io.EOF},
	})
}

// Fixed bytes are not preceded by a length: exactly n bytes are read. No bytes
// are nil without an error wherever the decoder is, because nothing is encoded
// for them, and a negative number of bytes is an error instead of a panic.
// Nothing is read when there is an error.
func TestDecodeFixed(t *testing.T) {
	tests := []struct {
		name string
		n    int
		data []byte
		want []byte
		read int
		err  error
	}{
		{"all of the data", 4, seq(4), seq(4), 4, nil},
		{"one byte", 1, seq(4), []byte{0x00}, 1, nil},
		{"part of the data", 3, seq(8), seq(3), 3, nil},
		{"more than a varint", 64, seq(70), seq(64), 64, nil},
		{"high bits", 2, []byte{0x80, 0xff, 0x01}, []byte{0x80, 0xff}, 2, nil},

		// After decoded data, no data is the end of the data: a struct whose last
		// field is no fixed bytes must be decoded from what it was encoded as.
		{"no bytes", 0, seq(4), nil, 0, nil},
		{"no bytes without data", 0, nil, nil, 0, nil},

		{"one byte longer than the data", 5, seq(4), nil, 0, io.ErrUnexpectedEOF},
		{"twice the data", 8, seq(4), nil, 0, io.ErrUnexpectedEOF},
		{"no data", 4, nil, nil, 0, io.EOF},

		{"negative", -1, seq(4), nil, 0, ErrNegativeLength},
		{"negative of all of the data", -4, seq(4), nil, 0, ErrNegativeLength},
		{"negative without data", -1, nil, nil, 0, ErrNegativeLength},
		{"smallest int", math.MinInt, seq(4), nil, 0, ErrNegativeLength},

		// The index of the decoder plus n overflows an int when part of the data
		// has been decoded, so n must be compared to the bytes that remain.
		{"largest int", math.MaxInt, seq(8), nil, 0, io.ErrUnexpectedEOF},
		{"largest int less a byte", math.MaxInt - 1, seq(8), nil, 0, io.ErrUnexpectedEOF},
		{"largest int32", math.MaxInt32, seq(8), nil, 0, io.ErrUnexpectedEOF},
	}

	for _, tc := range tests {
		fixed := func(d *Decoder) ([]byte, error) { return d.DecodeFixed(tc.n) }
		runDecodeTests(t, fixed, []decodeTest[[]byte]{
			{name: tc.name, data: tc.data, want: tc.want, read: tc.read, err: tc.err},
		})
	}

	// The bytes are a copy and do not alias the data: the data can be overwritten
	// once they are decoded, as ReadFrom does when it reuses its read buffer, and
	// neither writing nor appending to them modifies the data, which belongs to
	// the caller.
	t.Run("copy", func(t *testing.T) {
		data := seq(8)
		d := NewDecoder(data)

		got, err := d.DecodeFixed(3)
		if err != nil {
			t.Fatalf("could not decode fixed bytes: %v", err)
		}

		if len(got) != 3 || cap(got) != 3 {
			t.Fatalf("expected 3 bytes with a capacity of 3, got %d bytes with a capacity of %d", len(got), cap(got))
		}

		if &got[0] == &data[0] {
			t.Error("expected the fixed bytes to be a copy, got an alias of the data")
		}

		// Overwrite the data, including the bytes that have not been decoded.
		for i := range data {
			data[i] = 0xff
		}

		if want := seq(3); !bytes.Equal(got, want) {
			t.Errorf("fixed bytes were modified by writing to the data: want %x, got %x", want, got)
		}

		// Overwrite the fixed bytes and append to them.
		got[0] = 0xee
		got = append(got, 0xee, 0xef)
		if want := fill(0xff, 8); !bytes.Equal(data, want) {
			t.Errorf("data was modified by writing to the fixed bytes:\nwant %x\ngot  %x", want, data)
		}

		if want := []byte{0xee, 0x01, 0x02, 0xee, 0xef}; !bytes.Equal(got, want) {
			t.Errorf("unexpected fixed bytes after writing to them: want %x, got %x", want, got)
		}

		if c, err := d.DecodeByte(); err != nil || c != 0xff {
			t.Errorf("unexpected byte decoded after the fixed bytes: want 0xff, got %#x (%v)", c, err)
		}
	})

	// The copy is the only allocation, and nothing is allocated for no bytes or
	// for more bytes than remain, however many are asked for.
	t.Run("allocations", func(t *testing.T) {
		tests := []struct {
			name string
			n    int
			want float64
		}{
			{"all of the data", 64, 1},
			{"part of the data", 16, 1},
			{"no bytes", 0, 0},
			{"longer than the data", 65, 0},
			{"largest int", math.MaxInt, 0},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				// The bytes are kept, as a struct that decodes them keeps them, so
				// that the compiler cannot make the copy on the stack.
				d := NewDecoder(seq(64))
				if allocs := testing.AllocsPerRun(100, func() { d.i = 0; fixedSink, _ = d.DecodeFixed(tc.n) }); allocs != tc.want {
					t.Errorf("expected %v allocations to decode fixed bytes, got %v", tc.want, allocs)
				}
			})
		}
	})

	// Each read starts where the one before it stopped.
	t.Run("sequence", func(t *testing.T) {
		d := NewDecoder(slices.Clip(seq(8)))
		for i, want := range [][]byte{{0, 1, 2}, {3}, {4, 5, 6, 7}} {
			got, err := d.DecodeFixed(len(want))
			if err != nil {
				t.Fatalf("could not decode fixed bytes %d: %v", i, err)
			}

			if !bytes.Equal(got, want) {
				t.Errorf("unexpected fixed bytes %d decoded: want %x, got %x", i, want, got)
			}
		}

		if _, err := d.DecodeFixed(1); !errors.Is(err, io.EOF) {
			t.Errorf("expected io.EOF after all of the data is decoded, got %v", err)
		}
	})
}

// Fixed bytes are decoded into the bytes of the caller, such as the array field
// of a struct, without an allocation: exactly as many bytes as the destination
// has are read. No bytes are decoded without an error wherever the decoder is,
// as for DecodeFixed, and nothing is read or written when there is an error.
func TestDecodeFixedTo(t *testing.T) {
	tests := []struct {
		name string
		n    int
		data []byte
		want []byte
		read int
		err  error
	}{
		{"all of the data", 4, seq(4), seq(4), 4, nil},
		{"one byte", 1, seq(4), []byte{0x00}, 1, nil},
		{"part of the data", 3, seq(8), seq(3), 3, nil},
		{"more than a varint", 64, seq(70), seq(64), 64, nil},
		{"high bits", 2, []byte{0x80, 0xff, 0x01}, []byte{0x80, 0xff}, 2, nil},

		{"no bytes", 0, seq(4), nil, 0, nil},
		{"no bytes without data", 0, nil, nil, 0, nil},

		{"one byte longer than the data", 5, seq(4), nil, 0, io.ErrUnexpectedEOF},
		{"twice the data", 8, seq(4), nil, 0, io.ErrUnexpectedEOF},
		{"no data", 4, nil, nil, 0, io.EOF},
	}

	for _, tc := range tests {
		// The destination is filled with a marker and is returned as the value
		// that is decoded, which is nil if no bytes are or if there is an error.
		fixed := func(d *Decoder) ([]byte, error) {
			dst := fill(0xdd, tc.n)
			if err := d.DecodeFixedTo(dst); err != nil {
				if !bytes.Equal(dst, fill(0xdd, tc.n)) {
					t.Errorf("destination was modified with an error: got %x", dst)
				}
				return nil, err
			}

			if len(dst) == 0 {
				return nil, nil
			}
			return dst, nil
		}

		runDecodeTests(t, fixed, []decodeTest[[]byte]{
			{name: tc.name, data: tc.data, want: tc.want, read: tc.read, err: tc.err},
		})
	}

	// A nil destination has no bytes, as an empty one does.
	t.Run("nil destination", func(t *testing.T) {
		for _, data := range [][]byte{nil, seq(4)} {
			d := NewDecoder(data)
			if err := d.DecodeFixedTo(nil); err != nil || d.i != 0 {
				t.Errorf("expected nothing to be decoded from %d bytes, got %d bytes read (%v)", len(data), d.i, err)
			}
		}
	})

	// The same bytes are decoded, and the decoder is left where it would be, as
	// when the fixed bytes are returned as a copy.
	t.Run("same as DecodeFixed", func(t *testing.T) {
		data := seq(70)
		for _, n := range []int{0, 1, 16, 64, 70, 71, 200} {
			var (
				copied = NewDecoder(data)
				filled = NewDecoder(data)
				dst    = make([]byte, n)
			)

			// Both start after a byte that has been decoded.
			copied.DecodeByte()
			filled.DecodeByte()

			want, wantErr := copied.DecodeFixed(n)
			err := filled.DecodeFixedTo(dst)

			if err != wantErr || filled.i != copied.i {
				t.Errorf("unexpected result for %d bytes: want index %d (%v), got index %d (%v)", n, copied.i, wantErr, filled.i, err)
			}

			if err == nil && !bytes.Equal(dst, want) {
				t.Errorf("unexpected fixed bytes decoded for %d bytes: want %x, got %x", n, want, dst)
			}
		}
	})

	// An array field is decoded in place by slicing it, and part of an array is
	// decoded without the bytes around it being modified.
	t.Run("array", func(t *testing.T) {
		var s struct {
			id  [16]byte
			sum [8]byte
		}

		d := NewDecoder(seq(24))
		if err := d.DecodeFixedTo(s.id[:]); err != nil {
			t.Fatalf("could not decode fixed bytes: %v", err)
		}

		if err := d.DecodeFixedTo(s.sum[2:6]); err != nil {
			t.Fatalf("could not decode fixed bytes: %v", err)
		}

		if want := [16]byte(seq(16)); s.id != want {
			t.Errorf("unexpected array decoded: want %x, got %x", want, s.id)
		}

		if want := [8]byte{0, 0, 16, 17, 18, 19, 0, 0}; s.sum != want {
			t.Errorf("unexpected part of an array decoded: want %x, got %x", want, s.sum)
		}

		if c, err := d.DecodeByte(); err != nil || c != 20 {
			t.Errorf("unexpected byte decoded after the fixed bytes: want 0x14, got %#x (%v)", c, err)
		}
	})

	// The destination belongs to the caller and is a copy of the data: neither
	// is modified by writing to the other.
	t.Run("copy", func(t *testing.T) {
		var (
			data = seq(8)
			d    = NewDecoder(data)
			dst  = make([]byte, 3, 8)
		)

		if err := d.DecodeFixedTo(dst); err != nil {
			t.Fatalf("could not decode fixed bytes: %v", err)
		}

		for i := range data {
			data[i] = 0xff
		}

		if want := seq(3); !bytes.Equal(dst, want) {
			t.Errorf("fixed bytes were modified by writing to the data: want %x, got %x", want, dst)
		}

		// Only the length of the destination is written to, not its capacity.
		if want := make([]byte, 5); !bytes.Equal(dst[3:8], want) {
			t.Errorf("expected the capacity of the destination not to be written to, got %x", dst[3:8])
		}

		dst[0] = 0xee
		if want := fill(0xff, 8); !bytes.Equal(data, want) {
			t.Errorf("data was modified by writing to the fixed bytes:\nwant %x\ngot  %x", want, data)
		}
	})

	// Nothing is allocated, even when the destination is on the heap as the
	// field of a struct that is decoded is, or when there is an error.
	t.Run("does not allocate", func(t *testing.T) {
		type record struct{ sum [64]byte }

		tests := []struct {
			name string
			data []byte
		}{
			{"all of the data", seq(64)},
			{"part of the data", seq(128)},
			{"longer than the data", seq(63)},
			{"no data", nil},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				d := NewDecoder(tc.data)
				fixedRecord = &record{}

				allocs := testing.AllocsPerRun(100, func() {
					d.i = 0
					d.DecodeFixedTo(fixedRecord.(*record).sum[:])
				})

				if allocs != 0 {
					t.Errorf("expected no allocations to decode fixed bytes into an array, got %v", allocs)
				}
			})
		}
	})

	// Each read starts where the one before it stopped.
	t.Run("sequence", func(t *testing.T) {
		d := NewDecoder(slices.Clip(seq(8)))
		for i, want := range [][]byte{{0, 1, 2}, {3}, {4, 5, 6, 7}} {
			got := make([]byte, len(want))
			if err := d.DecodeFixedTo(got); err != nil {
				t.Fatalf("could not decode fixed bytes %d: %v", i, err)
			}

			if !bytes.Equal(got, want) {
				t.Errorf("unexpected fixed bytes %d decoded: want %x, got %x", i, want, got)
			}
		}

		if err := d.DecodeFixedTo(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Errorf("expected io.EOF after all of the data is decoded, got %v", err)
		}
	})
}

// The tests of a 16 byte identifier, which is decoded as fixed bytes.
func identifierTests[T ~[16]byte]() []decodeTest[T] {
	return []decodeTest[T]{
		{name: "all of the data", data: seq(16), want: T(seq(16)), read: 16},
		{name: "followed by data", data: seq(20), want: T(seq(16)), read: 16},
		{name: "zeros", data: fill(0x00, 16), want: T{}, read: 16},
		{name: "all bits set", data: fill(0xff, 17), want: T(fill(0xff, 16)), read: 16},

		{name: "one byte short", data: seq(15), err: io.ErrUnexpectedEOF},
		{name: "one byte", data: seq(1), err: io.ErrUnexpectedEOF},
		{name: "no data", err: io.EOF},
	}
}

func TestDecodeULID(t *testing.T) {
	runDecodeTests(t, (*Decoder).DecodeULID, identifierTests[ulid.ULID]())
}

func TestDecodeUUID(t *testing.T) {
	runDecodeTests(t, (*Decoder).DecodeUUID, identifierTests[uuid.UUID]())
}

// A timestamp is the varint of its unix nanoseconds and is decoded in UTC, which
// is compared here along with the instant in time. Zero is the zero time and not
// the unix epoch, which the encoder does not write.
func TestDecodeTime(t *testing.T) {
	ts := time.Date(2026, 12, 3, 18, 7, 0, 123456789, time.FixedZone("east", 5*60*60))

	runDecodeTests(t, (*Decoder).DecodeTime, []decodeTest[time.Time]{
		{name: "zero time", data: []byte{0x00}, want: time.Time{}, read: 1},
		{name: "zero time followed by data", data: []byte{0x00, 0x02}, want: time.Time{}, read: 1},
		{name: "one nanosecond after epoch", data: []byte{0x02}, want: time.Unix(0, 1).UTC(), read: 1},
		{name: "one nanosecond before epoch", data: []byte{0x01}, want: time.Unix(0, -1).UTC(), read: 1},
		{name: "300 nanoseconds after epoch", data: []byte{0xd8, 0x04}, want: time.Unix(0, 300).UTC(), read: 2},
		{name: "before epoch", data: []byte{0xd7, 0x04}, want: time.Date(1969, 12, 31, 23, 59, 59, 999999700, time.UTC), read: 2},
		{name: "timestamp", data: binary.AppendVarint(nil, ts.UnixNano()), want: ts.UTC(), read: 9},
		{name: "followed by data", data: []byte{0xd8, 0x04, 0xff}, want: time.Unix(0, 300).UTC(), read: 2},
		{name: "latest time", data: wire([]byte{0xfe}, fill(0xff, 8), []byte{0x01}), want: time.Unix(0, math.MaxInt64).UTC(), read: 10},
		{name: "earliest time", data: wire(fill(0xff, 9), []byte{0x01}), want: time.Unix(0, math.MinInt64).UTC(), read: 10},

		{name: "unterminated", data: []byte{0x80}, err: ErrParseVarInt},
		{name: "65 bits", data: wire(fill(0x80, 9), []byte{0x02}), err: ErrParseVarInt},
		{name: "no data", err: io.EOF},
	})
}

// A struct is a bool that is false for a nil struct, which is followed by
// nothing, and true for a struct that follows it. A struct of zero values is not
// a nil struct.
func TestDecodeStruct(t *testing.T) {
	type result struct {
		person person
		isNil  bool
	}

	// The fields that are decoded before an error are not compared.
	decode := func(d *Decoder) (out result, err error) {
		if out.isNil, err = d.DecodeStruct(&out.person); err != nil {
			out.person = person{}
		}
		return out, err
	}

	ada := person{id: 300, name: "ada"}

	runDecodeTests(t, decode, []decodeTest[result]{
		{name: "nil", data: []byte{0x00}, want: result{isNil: true}, read: 1},
		{name: "nil followed by data", data: []byte{0x00, 0xac, 0x02, 0x03, 'a', 'd', 'a'}, want: result{isNil: true}, read: 1},
		{name: "struct", data: []byte{0x01, 0xac, 0x02, 0x03, 'a', 'd', 'a'}, want: result{person: ada}, read: 7},
		{name: "struct followed by data", data: []byte{0x01, 0xac, 0x02, 0x03, 'a', 'd', 'a', 0x00}, want: result{person: ada}, read: 7},
		{name: "zero values", data: []byte{0x01, 0x00, 0x00}, want: result{}, read: 3},

		{name: "no data", err: io.EOF},
		{name: "invalid marker", data: []byte{0x02, 0xac, 0x02, 0x03, 'a', 'd', 'a'}, read: unspecified, err: ErrParseBoolean},
		{name: "without the struct", data: []byte{0x01}, read: unspecified, err: io.EOF},
		{name: "without its last field", data: []byte{0x01, 0xac, 0x02}, read: unspecified, err: io.EOF},
		{name: "invalid first field", data: []byte{0x01, 0x80}, read: unspecified, err: ErrParseVarInt},
		{name: "last field one byte short", data: []byte{0x01, 0xac, 0x02, 0x03, 'a', 'd'}, read: unspecified, err: io.ErrUnexpectedEOF},
	})

	// The error of the struct is returned as it is, and a struct that could not
	// be decoded is not a nil struct.
	t.Run("decode error", func(t *testing.T) {
		d := NewDecoder([]byte{0x01, 0x2a})

		isNil, err := d.DecodeStruct(rejecting{})
		if !errors.Is(err, errTestDecode) {
			t.Errorf("unexpected error: want %v, got %v", errTestDecode, err)
		}

		if isNil {
			t.Error("expected a struct that returned an error not to be nil")
		}
	})

	// A nil struct is not decoded: no method of the Decodable is called.
	t.Run("nil is not decoded", func(t *testing.T) {
		d := NewDecoder([]byte{0x00, 0x2a})

		isNil, err := d.DecodeStruct(rejecting{})
		if err != nil {
			t.Fatalf("could not decode nil struct: %v", err)
		}

		if !isNil || d.i != 1 {
			t.Errorf("expected a nil struct of 1 byte, got isNil=%t and %d bytes read", isNil, d.i)
		}
	})

	// A struct decodes its fields with the same decoder, including the structs
	// that are nested in it.
	t.Run("nested", func(t *testing.T) {
		tc := newMockTest("", naturalOrder, fullMock, zeroMock, fullMock)
		d := NewDecoder(slices.Clip(wire([]byte{0x01}, tc.wire, []byte{0x2a})))

		got := &MockData{order: naturalOrder}
		isNil, err := d.DecodeStruct(got)
		if err != nil {
			t.Fatalf("could not decode nested structs: %v", err)
		}

		if isNil || !reflect.DeepEqual(got, tc.mock) {
			t.Errorf("unexpected struct decoded (isNil=%t):\nwant %+v\ngot  %+v", isNil, tc.mock, got)
		}

		if c, err := d.DecodeByte(); err != nil || c != 0x2a {
			t.Errorf("unexpected byte decoded after the struct: want 0x2a, got %#x (%v)", c, err)
		}
	})
}

// A value that is longer than the data that remains must be an error, however
// long the data says that it is: the decoder must not panic, read past the end of
// the data or allocate space for a length that the data cannot hold.
func TestDecodeLongerThanData(t *testing.T) {
	var (
		frame = func(d *Decoder) error { _, err := d.Decode(); return err }
		str   = func(d *Decoder) error { _, err := d.DecodeString(); return err }
		strs  = func(d *Decoder) error { _, err := d.DecodeStringSlice(); return err }
		uid   = func(d *Decoder) error { _, err := d.DecodeUUID(); return err }

		// The uvarints of the largest int64, the number after it, which is
		// negative as an int, and the largest uint64.
		maxInt64  = wire(fill(0xff, 8), []byte{0x7f})
		minInt64  = wire(fill(0x80, 9), []byte{0x01})
		maxUint64 = wire(fill(0xff, 9), []byte{0x01})
	)

	tests := []struct {
		name   string
		decode func(*Decoder) error
		data   []byte
		want   error
	}{
		{"frame/all of the data", frame, []byte{0x02, 'a', 'b'}, nil},
		{"frame/one byte longer", frame, []byte{0x03, 'a', 'b'}, io.ErrUnexpectedEOF},
		{"frame/no data", frame, []byte{0x01}, io.ErrUnexpectedEOF},
		{"frame/length of max int64", frame, maxInt64, io.ErrUnexpectedEOF},
		{"frame/length of max int64 with data", frame, wire(maxInt64, seq(32)), io.ErrUnexpectedEOF},
		{"frame/length overflows int64", frame, minInt64, io.ErrUnexpectedEOF},
		{"frame/length of max uint64", frame, maxUint64, io.ErrUnexpectedEOF},

		{"string/all of the data", str, []byte{0x02, 'a', 'b'}, nil},
		{"string/one byte longer", str, []byte{0x03, 'a', 'b'}, io.ErrUnexpectedEOF},
		{"string/length overflows int64", str, minInt64, io.ErrUnexpectedEOF},

		// Every string is at least the byte of its length, so the data cannot
		// hold more strings than it has bytes.
		{"string slice/a string in every byte", strs, []byte{0x03, 0x00, 0x00, 0x00}, nil},
		{"string slice/one string more", strs, []byte{0x04, 0x00, 0x00, 0x00}, io.ErrUnexpectedEOF},
		{"string slice/no data", strs, []byte{0x01}, io.ErrUnexpectedEOF},
		{"string slice/count of max uint32", strs, []byte{0xff, 0xff, 0xff, 0xff, 0x0f}, io.ErrUnexpectedEOF},
		{"string slice/count of max int64", strs, maxInt64, io.ErrUnexpectedEOF},
		{"string slice/count overflows int64", strs, minInt64, io.ErrUnexpectedEOF},
		{"string slice/count of max uint64", strs, maxUint64, io.ErrUnexpectedEOF},

		{"uuid/all of the data", uid, seq(16), nil},
		{"uuid/one byte short", uid, seq(15), io.ErrUnexpectedEOF},
		{"uuid/one byte", uid, seq(1), io.ErrUnexpectedEOF},
		{"uuid/no data", uid, nil, io.EOF},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// The capacity is limited to the data so that reading past the end
			// of it panics instead of reading bytes that are not part of it.
			d := NewDecoder(slices.Clip(tc.data))

			if r := catch(func() {
				if err := tc.decode(d); !errors.Is(err, tc.want) {
					t.Errorf("unexpected error: want %v, got %v", tc.want, err)
				}
			}); r != nil {
				t.Errorf("unexpected panic: %v", r)
			}
		})
	}
}

// A length that the caller reads from the data and converts to an int, as a
// struct with a field of fixed bytes does, must not panic when it is longer than
// the data. The decoder is past the nine bytes of the length when the fixed bytes
// are decoded, so the lengths from the largest int64 less eight overflow an int
// when they are added to its index, and the lengths over the largest int64 are
// negative as an int.
func TestDecodeFixedLengthFromData(t *testing.T) {
	if bits.UintSize < 64 {
		t.Skip("the lengths are converted to other numbers where an int is 32 bits")
	}

	tests := []struct {
		name string
		data []byte
		want []byte
		err  error
	}{
		{"all of the data", []byte{0x03, 'a', 'b', 'c'}, []byte("abc"), nil},
		{"one byte longer", []byte{0x04, 'a', 'b', 'c'}, nil, io.ErrUnexpectedEOF},
		{"max uint32", wire([]byte{0xff, 0xff, 0xff, 0xff, 0x0f}, seq(32)), nil, io.ErrUnexpectedEOF},
		{"largest that does not overflow", wire([]byte{0xf6}, fill(0xff, 7), []byte{0x7f}, seq(32)), nil, io.ErrUnexpectedEOF},
		{"smallest that overflows", wire([]byte{0xf7}, fill(0xff, 7), []byte{0x7f}, seq(32)), nil, io.ErrUnexpectedEOF},
		{"max int64", wire(fill(0xff, 8), []byte{0x7f}, seq(32)), nil, io.ErrUnexpectedEOF},
		{"smallest that is negative", wire(fill(0x80, 9), []byte{0x01}, seq(32)), nil, ErrNegativeLength},
		{"max uint64", wire(fill(0xff, 9), []byte{0x01}, seq(32)), nil, ErrNegativeLength},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDecoder(slices.Clip(tc.data))

			n, err := d.DecodeUint64()
			if err != nil {
				t.Fatalf("could not decode length: %v", err)
			}

			var got []byte
			if r := catch(func() { got, err = d.DecodeFixed(int(n)) }); r != nil {
				t.Fatalf("unexpected panic for a length of %d: %v", n, r)
			}

			if !errors.Is(err, tc.err) {
				t.Errorf("unexpected error: want %v, got %v", tc.err, err)
			}

			if !bytes.Equal(got, tc.want) {
				t.Errorf("unexpected fixed bytes decoded: want %x, got %x", tc.want, got)
			}
		})
	}
}

//===========================================================================
// Decoder Operations
//===========================================================================

// modelUvarint reads a uvarint of at most max bytes from the start of the data
// with encoding/binary and returns it with the number of bytes that it is.
func modelUvarint(data []byte, max int) (v uint64, n int, ok bool) {
	if v, n = binary.Uvarint(data); n <= 0 || n > max {
		return 0, 0, false
	}
	return v, n, true
}

// modelFrame reads a frame from the start of the data and returns its bytes
// with the number of bytes that its length and its bytes are together.
func modelFrame(data []byte) (frame []byte, n int, ok bool) {
	size, n, ok := modelUvarint(data, binary.MaxVarintLen64)
	if !ok || size > uint64(len(data)-n) {
		return nil, 0, false
	}
	return data[n : n+int(size)], n + int(size), true
}

// modelStrings reads a string slice from the start of the data, which is nil
// when it has no strings.
func modelStrings(data []byte) (strs []string, n int, ok bool) {
	count, n, ok := modelUvarint(data, binary.MaxVarintLen64)
	if !ok || count > uint64(len(data)-n) {
		return nil, 0, false
	}

	for range count {
		frame, k, ok := modelFrame(data[n:])
		if !ok {
			return nil, 0, false
		}

		strs = append(strs, string(frame))
		n += k
	}
	return strs, n, true
}

// A person that is decoded as a struct, which is nil when its marker is false.
type decodedPerson struct {
	person person
	isNil  bool
}

// modelStruct reads a person from the start of the data as a struct: its marker
// and, if the marker is true, its id and its name.
func modelStruct(data []byte) (p decodedPerson, n int, ok bool) {
	if len(data) == 0 || data[0] > 0x01 {
		return decodedPerson{}, 0, false
	}

	if data[0] == 0x00 {
		return decodedPerson{isNil: true}, 1, true
	}

	id, k, ok := modelUvarint(data[1:], binary.MaxVarintLen64)
	if !ok {
		return decodedPerson{}, 0, false
	}

	name, m, ok := modelFrame(data[1+k:])
	if !ok {
		return decodedPerson{}, 0, false
	}
	return decodedPerson{person: person{id: id, name: string(name)}}, 1 + k + m, true
}

// The number of methods that an operation chooses from.
const decoderOperations = 15

// The numbers of fixed bytes that the largest arguments of an operation decode,
// none of which can be decoded from the data of these tests: they are negative
// or longer than the data, and some overflow the index of the decoder.
var invalidLengths = [...]int{-1, -256, math.MinInt, math.MaxInt, math.MaxInt - 8, math.MaxInt32}

// The smallest argument that decodes an invalid number of fixed bytes.
const invalidLength = 256 - len(invalidLengths)

// Returns the number of fixed bytes that an operation decodes for its argument.
func fixedLength(arg byte) int {
	if int(arg) >= invalidLength {
		return invalidLengths[int(arg)-invalidLength]
	}
	return int(arg)
}

// Compares the decoder to a model that reads the data with encoding/binary for
// a sequence of operations. Each operation is two bytes: the method that decodes
// a value and its argument.
//
// When the model reads a value, the decoder must return that value without an
// error and must have read the same number of bytes. When the model does not,
// which is when the data is malformed or too short, the decoder must return an
// error and the zero value without a panic. The decoder must never leave the
// data, go backwards or modify the data. Returns the number of operations that
// decoded a value.
func checkDecodes(t *testing.T, data, ops []byte) (decoded int) {
	t.Helper()

	// The capacity is limited to the data so that reading past the end of it
	// panics instead of reading bytes that are not part of it.
	orig := bytes.Clone(data)
	d := NewDecoder(slices.Clip(data))

	for i := 0; i+1 < len(ops); i += 2 {
		var (
			start     = d.i
			rest      = orig[start:]
			arg       = ops[i+1]
			got, want any
			read      int
			ok        bool
			err       error
		)

		// Bytes are compared as strings so that a nil slice is the same as an
		// empty slice.
		switch ops[i] % decoderOperations {
		case 0:
			var frame, out []byte
			frame, read, ok = modelFrame(rest)
			out, err = d.Decode()
			got, want = string(out), string(frame)
		case 1:
			var frame []byte
			frame, read, ok = modelFrame(rest)
			want = string(frame)
			got, err = d.DecodeString()
		case 2:
			want, read, ok = modelStrings(rest)
			got, err = d.DecodeStringSlice()
		case 3, 5:
			if ok = len(rest) > 0; ok {
				want, read = rest[0], 1
			}

			if ops[i]%decoderOperations == 3 {
				got, err = d.DecodeByte()
			} else {
				got, err = d.DecodeUint8()
			}
		case 4:
			if ok = len(rest) > 0 && rest[0] <= 0x01; ok {
				want, read = rest[0] == 0x01, 1
			}
			got, err = d.DecodeBool()
		case 6:
			var v uint64
			if v, read, ok = modelUvarint(rest, binary.MaxVarintLen32); ok && v > math.MaxUint32 {
				read, ok = 0, false
			}
			want = uint32(v)
			got, err = d.DecodeUint32()
		case 7:
			want, read, ok = modelUvarint(rest, binary.MaxVarintLen64)
			got, err = d.DecodeUint64()
		case 8:
			var v int64
			if v, read = binary.Varint(rest); read > 0 {
				ok = true
			}
			want = v
			got, err = d.DecodeInt64()
		case 9:
			n := fixedLength(arg)
			if ok = n >= 0 && n <= len(rest); ok {
				want, read = string(rest[:n]), n
			}

			var out []byte
			out, err = d.DecodeFixed(n)
			got = string(out)
		case 10:
			if ok = len(rest) >= 16; ok {
				want, read = ulid.ULID(rest[:16]), 16
			}
			got, err = d.DecodeULID()
		case 11:
			if ok = len(rest) >= 16; ok {
				want, read = uuid.UUID(rest[:16]), 16
			}
			got, err = d.DecodeUUID()
		case 12:
			var v int64
			if v, read = binary.Varint(rest); read > 0 {
				ok = true
			}

			if v == 0 {
				want = time.Time{}
			} else {
				want = time.Unix(0, v).UTC()
			}
			got, err = d.DecodeTime()
		case 13:
			var out decodedPerson
			want, read, ok = modelStruct(rest)
			if out.isNil, err = d.DecodeStruct(&out.person); err != nil {
				// The fields that are decoded before an error are not compared.
				out.person = person{}
			}
			got = out
		case 14:
			// The fixed bytes are decoded into a destination of the length of the
			// argument, which must not be modified if they cannot be decoded.
			n := int(arg)
			if ok = n <= len(rest); ok {
				want, read = string(rest[:n]), n
			}

			dst := fill(0xdd, n)
			if err = d.DecodeFixedTo(dst); err != nil {
				if !bytes.Equal(dst, fill(0xdd, n)) {
					t.Fatalf("operation %d: destination was modified with the error %v: %x", i/2, err, dst)
				}
				dst = nil
			}
			got = string(dst)
		}

		if d.i < start || d.i > len(orig) {
			t.Fatalf("operation %d: decoder index %d is outside of the data that remained: %d to %d", i/2, d.i, start, len(orig))
		}

		if !ok {
			if err == nil {
				t.Fatalf("operation %d: expected an error decoding %x, got %#v", i/2, rest, got)
			}

			if !reflect.ValueOf(got).IsZero() {
				t.Fatalf("operation %d: expected the zero value with the error %v, got %#v", i/2, err, got)
			}
			continue
		}

		if err != nil {
			t.Fatalf("operation %d: unexpected error decoding %x: %v", i/2, rest, err)
		}

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("operation %d: unexpected value decoded from %x:\nwant %#v\ngot  %#v", i/2, rest, want, got)
		}

		if n := d.i - start; n != read {
			t.Fatalf("operation %d: unexpected number of bytes read from %x: want %d, got %d", i/2, rest, read, n)
		}
		decoded++
	}

	if !bytes.Equal(d.buf, orig) {
		t.Fatalf("data was modified by decoding:\nwant %x\ngot  %x", orig, d.buf)
	}
	return decoded
}

// Returns data that the operations decode a value from, the encoding of a value
// for each operation, and the number of values that are decoded from it, which
// is every operation but the fixed bytes of an invalid length. The data is
// written with encoding/binary so that it is independent of the encoder.
func operationsData(ops []byte) (data []byte, values int) {
	for i := 0; i+1 < len(ops); i += 2 {
		arg := ops[i+1]
		values++

		switch ops[i] % decoderOperations {
		case 0, 1:
			data = append(binary.AppendUvarint(data, uint64(arg)), seq(int(arg))...)
		case 2:
			count := int(arg % 5)
			data = binary.AppendUvarint(data, uint64(count))
			for j := range count {
				n := int(arg)%40 + j
				data = append(binary.AppendUvarint(data, uint64(n)), fill('t', n)...)
			}
		case 3, 5:
			data = append(data, arg)
		case 4:
			data = append(data, arg&1)
		case 6:
			data = binary.AppendUvarint(data, uint64(arg)<<(arg%25))
		case 7:
			data = binary.AppendUvarint(data, uint64(arg)<<(arg%57))
		case 8, 12:
			data = binary.AppendVarint(data, (int64(arg)-128)<<(arg%56))
		case 9:
			if int(arg) >= invalidLength {
				values--
				continue
			}
			data = append(data, seq(int(arg))...)
		case 14:
			data = append(data, seq(int(arg))...)
		case 10, 11:
			data = append(data, fill(arg, 16)...)
		case 13:
			data = append(data, arg&1)
			if arg&1 == 1 {
				data = binary.AppendUvarint(data, uint64(arg)<<20)
				data = append(binary.AppendUvarint(data, uint64(arg/4)), fill('p', int(arg/4))...)
			}
		}
	}
	return data, values
}

func TestDecoderOperations(t *testing.T) {
	// The sequences are random but the same in every run of the test.
	rng := rand.New(rand.NewPCG(0x6c616e69, 0x6465636f))

	for range 2000 {
		ops := make([]byte, 2*(1+rng.IntN(40)))
		for j := range ops {
			ops[j] = byte(rng.UintN(256))
		}

		// Every operation decodes the value that was written for it.
		data, values := operationsData(ops)
		if decoded := checkDecodes(t, data, ops); decoded != values {
			t.Fatalf("expected %d values to be decoded from %x, decoded %d", values, data, decoded)
		}

		// The data ends part of the way through, so the operations after its
		// end cannot decode a value.
		checkDecodes(t, data[:rng.IntN(len(data)+1)], ops)

		// A byte is changed, after which the operations may be decoding the
		// bytes of other values.
		if len(data) > 0 {
			corrupt := bytes.Clone(data)
			corrupt[rng.IntN(len(corrupt))] = byte(rng.UintN(256))
			checkDecodes(t, corrupt, ops)
		}

		// The data is not the encoding of any value.
		noise := make([]byte, rng.IntN(64))
		for j := range noise {
			noise[j] = byte(rng.UintN(256))
		}
		checkDecodes(t, noise, ops)
	}
}

func FuzzDecoder(f *testing.F) {
	// Data that the operations decode a value from, and the first half of it.
	for _, ops := range [][]byte{
		{},
		{0, 5, 1, 3, 2, 7, 3, 9, 4, 1, 5, 200, 6, 250},
		{7, 250, 8, 0, 9, 16, 10, 1, 11, 2, 12, 77, 13, 41, 13, 40},
		{2, 44, 0, 255, 9, 0, 13, 255, 12, 128, 4, 0},
		{3, 1, 9, 250, 9, 252, 9, 254, 9, 3, 9, 0},
		{14, 0, 14, 1, 4, 1, 14, 64, 14, 255, 3, 7},
	} {
		data, _ := operationsData(ops)
		f.Add(data, ops)
		f.Add(data[:len(data)/2], ops)
	}

	// Lengths that are longer than the data, bools that are neither true nor
	// false and varints that do not end, decoded by every method.
	every := make([]byte, 2*decoderOperations)
	for i := range decoderOperations {
		every[2*i], every[2*i+1] = byte(i), 0xff
	}

	f.Add([]byte{}, every)
	f.Add(fill(0xff, 64), every)
	f.Add(fill(0x80, 64), every)
	f.Add(fill(0x7f, 64), every)
	f.Add(wire(fill(0xff, 8), []byte{0x7f}, seq(32)), []byte{7, 0, 9, 253, 0, 0, 2, 0})

	f.Fuzz(func(t *testing.T, data, ops []byte) {
		checkDecodes(t, data, ops)
	})
}

//===========================================================================
// Benchmarks
//===========================================================================

// Throughput of each decoding method reading the same value from the start of
// the data: the index of the decoder is reset instead of creating a decoder.
func BenchmarkDecode(b *testing.B) {
	for _, size := range []int{16, 1024, 65536} {
		b.Run(fmt.Sprintf("frame/size=%d", size), func(b *testing.B) {
			d := NewDecoder(wire(binary.AppendUvarint(nil, uint64(size)), seq(size)))

			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				d.i = 0
				d.Decode()
			}
		})
	}

	for _, size := range []int{16, 1024} {
		b.Run(fmt.Sprintf("string/size=%d", size), func(b *testing.B) {
			d := NewDecoder(wire(binary.AppendUvarint(nil, uint64(size)), fill('s', size)))

			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				d.i = 0
				d.DecodeString()
			}
		})
	}

	b.Run("strings/count=16", func(b *testing.B) {
		data := []byte{16}
		for range 16 {
			data = append(append(data, 48), fill('s', 48)...)
		}
		d := NewDecoder(data)

		b.ReportAllocs()
		for b.Loop() {
			d.i = 0
			d.DecodeStringSlice()
		}
	})

	b.Run("fixed/size=64", func(b *testing.B) {
		d := NewDecoder(seq(64))

		b.SetBytes(64)
		b.ReportAllocs()
		for b.Loop() {
			d.i = 0
			d.DecodeFixed(64)
		}
	})

	b.Run("byte", func(b *testing.B) {
		d := NewDecoder([]byte{0x2a})

		b.ReportAllocs()
		for b.Loop() {
			d.i = 0
			d.DecodeByte()
		}
	})

	for _, v := range []uint64{1, 1 << 40, math.MaxUint64} {
		b.Run(fmt.Sprintf("uint64/bytes=%d", wantUvarintLen(v)), func(b *testing.B) {
			d := NewDecoder(binary.AppendUvarint(nil, v))

			b.ReportAllocs()
			for b.Loop() {
				d.i = 0
				d.DecodeUint64()
			}
		})
	}

	b.Run("uint32", func(b *testing.B) {
		d := NewDecoder(binary.AppendUvarint(nil, math.MaxUint32))

		b.ReportAllocs()
		for b.Loop() {
			d.i = 0
			d.DecodeUint32()
		}
	})

	b.Run("int64", func(b *testing.B) {
		d := NewDecoder(binary.AppendVarint(nil, -1<<40))

		b.ReportAllocs()
		for b.Loop() {
			d.i = 0
			d.DecodeInt64()
		}
	})

	b.Run("time", func(b *testing.B) {
		ts := time.Date(2026, 12, 3, 18, 7, 0, 123456789, time.UTC)
		d := NewDecoder(binary.AppendVarint(nil, ts.UnixNano()))

		b.ReportAllocs()
		for b.Loop() {
			d.i = 0
			d.DecodeTime()
		}
	})

	b.Run("ulid", func(b *testing.B) {
		d := NewDecoder(seq(16))

		b.ReportAllocs()
		for b.Loop() {
			d.i = 0
			d.DecodeULID()
		}
	})

	b.Run("struct", func(b *testing.B) {
		var (
			msg = &person{}
			d   = NewDecoder(wire([]byte{0x01}, binary.AppendUvarint(nil, 1<<40), []byte{12}, []byte("ada lovelace")))
		)

		b.ReportAllocs()
		for b.Loop() {
			d.i = 0
			d.DecodeStruct(msg)
		}
	})
}

// Unmarshal a message of a number and a string of each size.
func BenchmarkUnmarshal(b *testing.B) {
	for _, n := range []int{16, 500, 4000, 60000} {
		// The benchmarks are named for the size of the encoding, without the
		// size of the frame that it is unmarshaled from.
		encoding := wire([]byte{0x07}, binary.AppendUvarint(nil, uint64(n)), fill('n', n))
		data := framed(encoding)

		b.Run(fmt.Sprintf("size=%d", len(encoding)), func(b *testing.B) {
			msg := &person{}

			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				if err := Unmarshal(data, msg); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
