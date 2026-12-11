package lani

import (
	"bufio"
	"bytes"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/iotest"
	"time"
	"uuid"

	"go.rtnl.ai/ulid"
)

//============================================================================
// Mock Data
//============================================================================

type MockData struct {
	F1    []byte
	F2    string
	F3    []string
	F4    byte
	F5    bool
	F6    uint8
	F7    uint32
	F8    uint64
	F9    int64
	F10   [64]byte
	F11   ulid.ULID
	F12   uuid.UUID
	F13   time.Time
	F14   *MockData
	order []int
}

// Sizes of F4-F5 (3 bytes) + F10 (64 bytes) + F11 (16 bytes) + F12 (16 bytes) + F14 isNil (1 byte)
const mockFixedSize = 3 + 64 + 16 + 16 + 1

func (m *MockData) Size() int {
	size := mockFixedSize +
		SizeUvarint(uint64(len(m.F1))) + len(m.F1) +
		SizeUvarint(uint64(len(m.F2))) + len(m.F2) +
		SizeUvarint(uint64(m.F7)) + SizeUvarint(m.F8) + SizeVarint(m.F9) +
		SizeTime(m.F13)

	if m.F14 != nil {
		size += m.F14.Size()
	}

	size += SizeUvarint(uint64(len(m.F3)))
	for _, s := range m.F3 {
		size += SizeUvarint(uint64(len(s))) + len(s)
	}

	return size
}

func (m *MockData) Encode(e *Encoder) (n int, err error) {
	var p int
	for _, o := range m.order {
		switch o {
		case 1:
			p, err = e.Encode(m.F1)
		case 2:
			p, err = e.EncodeString(m.F2)
		case 3:
			p, err = e.EncodeStringSlice(m.F3)
		case 4:
			p, err = e.EncodeByte(m.F4)
		case 5:
			p, err = e.EncodeBool(m.F5)
		case 6:
			p, err = e.EncodeUint8(m.F6)
		case 7:
			p, err = e.EncodeUint32(m.F7)
		case 8:
			p, err = e.EncodeUint64(m.F8)
		case 9:
			p, err = e.EncodeInt64(m.F9)
		case 10:
			p, err = e.EncodeFixed(m.F10[:])
		case 11:
			p, err = e.EncodeULID(m.F11)
		case 12:
			p, err = e.EncodeUUID(m.F12)
		case 13:
			p, err = e.EncodeTime(m.F13)
		case 14:
			p, err = e.EncodeStruct(m.F14)
		default:
			err = fmt.Errorf("invalid order: %d", o)
		}

		if err != nil {
			return n + p, err
		}
		n += p
	}

	return n, nil
}

func (m *MockData) Decode(d *Decoder) (err error) {
	for _, o := range m.order {
		switch o {
		case 1:
			m.F1, err = d.Decode()
		case 2:
			m.F2, err = d.DecodeString()
		case 3:
			m.F3, err = d.DecodeStringSlice()
		case 4:
			m.F4, err = d.DecodeByte()
		case 5:
			m.F5, err = d.DecodeBool()
		case 6:
			m.F6, err = d.DecodeUint8()
		case 7:
			m.F7, err = d.DecodeUint32()
		case 8:
			m.F8, err = d.DecodeUint64()
		case 9:
			m.F9, err = d.DecodeInt64()
		case 10:
			err = d.DecodeFixedTo(m.F10[:])
		case 11:
			m.F11, err = d.DecodeULID()
		case 12:
			m.F12, err = d.DecodeUUID()
		case 13:
			m.F13, err = d.DecodeTime()
		case 14:
			var isNil bool
			m.F14 = &MockData{order: m.order}
			if isNil, err = d.DecodeStruct(m.F14); isNil {
				m.F14 = nil
			}
		default:
			err = fmt.Errorf("invalid order: %d", o)
		}

		if err != nil {
			return err
		}
	}
	return nil
}

// Returns a mock data struct with random values in every field; F14 has an 80%
// chance of being another random mock data struct whose own F14 is always nil
// and which shares the order of its parent, as Decode expects.
func randomMockData() *MockData {
	m := randomMockLeaf()
	if rand.IntN(5) != 0 {
		m.F14 = randomMockLeaf()
		m.F14.order = m.order
	}
	return m
}

// Returns a random mock data struct with a nil F14.
func randomMockLeaf() *MockData {
	m := &MockData{
		F1:  make([]byte, 32+rand.IntN(1024-32+1)),
		F2:  randomString(),
		F3:  make([]string, rand.IntN(43)),
		F4:  byte(rand.UintN(256)),
		F5:  rand.IntN(2) == 0,
		F6:  uint8(rand.UintN(256)),
		F7:  rand.Uint32(),
		F8:  rand.Uint64(),
		F9:  int64(rand.Uint64()),
		F11: ulid.Make(),
		F12: uuid.New(),
		// Any int64 of unix nanoseconds is a time between minTime and maxTime; it
		// is in UTC because that is what the decoder returns.
		F13: time.Unix(0, int64(rand.Uint64())).In(time.UTC),
		// A permutation of 0-13 that is shifted below to the field numbers 1-14.
		order: rand.Perm(14),
	}

	crand.Read(m.F1)
	crand.Read(m.F10[:])

	for i := range m.F3 {
		m.F3[i] = randomString()
	}

	if len(m.F3) == 0 {
		m.F3 = nil
	}

	for i := range m.order {
		m.order[i]++
	}

	return m
}

// Returns a random string of 5 to 12 printable ASCII characters (space to tilde).
func randomString() string {
	s := make([]byte, 5+rand.IntN(12-5+1))
	for i := range s {
		s[i] = byte(' ' + rand.IntN('~'-' '+1))
	}
	return string(s)
}

// The orders that the fields of the fixed mock data structs are encoded in.
var (
	naturalOrder  = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14}
	reversedOrder = []int{14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}

	// F14 is neither first nor last, so the fields of a parent are encoded on
	// both sides of its nested struct.
	shuffledOrder = []int{9, 3, 12, 1, 6, 14, 10, 2, 13, 5, 8, 11, 4, 7}
)

// Returns a mock data struct with a value in every field but F14, which is nil,
// and the encoding of each of its fields, where fields[i] is the encoding of
// field i+1. The encodings are written out by hand so that they are independent
// of the encoder.
func fullMock() (m *MockData, fields [14][]byte) {
	m = &MockData{
		F1:  []byte{0xde, 0xad, 0xbe, 0xef},
		F2:  "héllo",
		F3:  []string{"a", "", "bc"},
		F4:  0x7f,
		F5:  true,
		F6:  200,
		F7:  300,
		F8:  1 << 32,
		F9:  -2,
		F11: ulid.ULID{0x01, 0x93, 0x8a, 0x4c, 0x5e, 0x00, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13},
		F12: uuid.UUID{0xf8, 0x1d, 0x4f, 0xae, 0x7d, 0xec, 0x41, 0xd0, 0xa7, 0x65, 0x00, 0xa0, 0xc9, 0x1e, 0x6b, 0xf6},
		F13: time.Unix(0, 300).In(time.UTC),
	}
	copy(m.F10[:], seq(64))

	fields = [14][]byte{
		{0x04, 0xde, 0xad, 0xbe, 0xef},          // F1: the length and then the bytes
		{0x06, 'h', 0xc3, 0xa9, 'l', 'l', 'o'},  // F2: the length in bytes, é is two
		{0x03, 0x01, 'a', 0x00, 0x02, 'b', 'c'}, // F3: the count and then a frame per string
		{0x7f},                                  // F4
		{0x01},                                  // F5
		{0xc8},                                  // F6
		{0xac, 0x02},                            // F7: the uvarint of 300
		{0x80, 0x80, 0x80, 0x80, 0x10},          // F8: the uvarint of 1<<32
		{0x03},                                  // F9: the zig-zag varint of -2
		seq(64),                                 // F10: the bytes without a length
		{0x01, 0x93, 0x8a, 0x4c, 0x5e, 0x00, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13}, // F11
		{0xf8, 0x1d, 0x4f, 0xae, 0x7d, 0xec, 0x41, 0xd0, 0xa7, 0x65, 0x00, 0xa0, 0xc9, 0x1e, 0x6b, 0xf6}, // F12
		{0xd8, 0x04}, // F13: the zig-zag varint of 300 nanoseconds
		{0x00},       // F14: nil
	}

	return m, fields
}

// Returns a mock data struct with the zero value in every field and the encoding
// of each of its fields, as fullMock does. A nil frame, a nil string slice, the
// zero time and a nil struct are each encoded as a single zero byte.
func zeroMock() (m *MockData, fields [14][]byte) {
	for i := range fields {
		fields[i] = []byte{0x00}
	}

	fields[9] = fill(0x00, 64)
	fields[10] = fill(0x00, 16)
	fields[11] = fill(0x00, 16)
	return &MockData{}, fields
}

// A mock data struct, the bytes that it must be encoded to and decoded from, and
// the frame of those bytes that it must be marshaled to and unmarshaled from.
type mockTest struct {
	name  string
	mock  *MockData
	wire  []byte
	frame []byte
}

// Returns a test of the mock data structs that are made by the given functions,
// each of which is nested in F14 of the one before it; all of them encode their
// fields in the given order. The expected encoding is the encodings of the fields
// joined in that order, where a nested struct is preceded by 0x01.
func newMockTest(name string, order []int, mocks ...func() (*MockData, [14][]byte)) mockTest {
	tc := mockTest{name: name}
	for _, mock := range slices.Backward(mocks) {
		m, fields := mock()
		m.order = order

		if tc.mock != nil {
			m.F14 = tc.mock
			fields[13] = wire([]byte{0x01}, tc.wire)
		}

		tc.mock, tc.wire = m, nil
		for _, field := range order {
			tc.wire = append(tc.wire, fields[field-1]...)
		}
	}

	tc.frame = framed(tc.wire)
	return tc
}

func mockTests() []mockTest {
	return []mockTest{
		newMockTest("zero value", naturalOrder, zeroMock),
		newMockTest("all fields", naturalOrder, fullMock),
		newMockTest("reversed order", reversedOrder, fullMock),
		newMockTest("shuffled order", shuffledOrder, fullMock),
		newMockTest("nested", naturalOrder, fullMock, zeroMock),
		newMockTest("nested in shuffled order", shuffledOrder, fullMock, zeroMock),
		newMockTest("nested twice", reversedOrder, zeroMock, fullMock, fullMock),
	}
}

// sized is an Encodable that reports a size other than the number of bytes that
// it encodes.
type sized struct {
	Encodable
	size int
}

func (s sized) Size() int { return s.size }

// empty is an Encodable and Decodable without any fields, which is encoded as no
// bytes: its frame is only the size of zero.
type empty struct{}

func (empty) Size() int                    { return 0 }
func (empty) Encode(*Encoder) (int, error) { return 0, nil }
func (empty) Decode(*Decoder) error        { return nil }

// counters is an Encodable and Decodable that is decoded without an allocation,
// so that the allocations of ReadFrom itself can be counted.
type counters struct {
	id    ulid.ULID
	term  uint64
	index uint64
	live  bool
}

func (c *counters) Size() int {
	return 16 + wantUvarintLen(c.term) + wantUvarintLen(c.index) + 1
}

func (c *counters) Encode(e *Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(c.id); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint64(c.term); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint64(c.index); err != nil {
		return n + m, err
	}
	n += m

	m, err = e.EncodeBool(c.live)
	return n + m, err
}

func (c *counters) Decode(d *Decoder) (err error) {
	if c.id, err = d.DecodeULID(); err != nil {
		return err
	}

	if c.term, err = d.DecodeUint64(); err != nil {
		return err
	}

	if c.index, err = d.DecodeUint64(); err != nil {
		return err
	}

	c.live, err = d.DecodeBool()
	return err
}

// packet is an Encodable and Decodable that keeps the slices that the decoder
// returns for its four fixed bytes and for its frame, without copying them.
type packet struct {
	head []byte
	body []byte
}

func (p *packet) Size() int {
	return len(p.head) + wantUvarintLen(uint64(len(p.body))) + len(p.body)
}

func (p *packet) Encode(e *Encoder) (n int, err error) {
	if n, err = e.EncodeFixed(p.head); err != nil {
		return n, err
	}

	m, err := e.Encode(p.body)
	return n + m, err
}

func (p *packet) Decode(d *Decoder) (err error) {
	if p.head, err = d.DecodeFixed(4); err != nil {
		return err
	}
	p.body, err = d.Decode()
	return err
}

var (
	errTestWrite = errors.New("test write failure")
	errTestRead  = errors.New("test read failure")
)

// failWriter is a writer that accepts a limited number of bytes and then fails;
// it counts the calls to Write and keeps the bytes that it accepted.
type failWriter struct {
	limit int
	calls int
	buf   bytes.Buffer
}

func (w *failWriter) Write(p []byte) (int, error) {
	w.calls++
	if n := w.limit - w.buf.Len(); len(p) > n {
		w.buf.Write(p[:n])
		return n, errTestWrite
	}
	return w.buf.Write(p)
}

// shortWriter is a misbehaving writer that accepts a limited number of bytes and
// then writes fewer bytes than it is given without returning an error.
type shortWriter struct {
	limit int
	buf   bytes.Buffer
}

func (w *shortWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p[:min(len(p), w.limit-w.buf.Len())])
}

// raw is an Encodable and Decodable that is encoded as exactly its bytes, without
// a length, and decoded from all of the bytes that remain in the decoder, so that
// a test can choose the size of its frame.
type raw []byte

func (r raw) Size() int                      { return len(r) }
func (r raw) Encode(e *Encoder) (int, error) { return e.EncodeFixed(r) }

func (r *raw) Decode(d *Decoder) (err error) {
	*r, err = d.DecodeFixed(len(d.buf) - d.i)
	return err
}

// Returns the order of the fields of a mock data struct for a fuzz seed: a
// permutation of the field numbers 1-14 that is always the same for a seed.
func fuzzOrder(seed uint64) []int {
	order := rand.New(rand.NewPCG(seed, seed)).Perm(14)
	for i := range order {
		order[i]++
	}
	return order
}

//============================================================================
// Fuzz Test Encoding and Decoding
//============================================================================

func TestMarshal(t *testing.T) {
	t.Run("wire format", func(t *testing.T) {
		type test struct {
			name string
			v    Encodable
			want []byte
		}

		// The data is a frame: the size of the encoding and then the encoding.
		tests := []test{
			{"pointer receiver", &person{id: 300, name: "ada"}, []byte{0x06, 0xac, 0x02, 0x03, 'a', 'd', 'a'}},
			{"value receiver", flag(0x2a), []byte{0x01, 0x2a}},
			{"slice", blob("ab"), []byte{0x03, 0x02, 'a', 'b'}},
			{"no fields", empty{}, []byte{0x00}},
			{"largest size of one byte", raw(seq(127)), wire([]byte{0x7f}, seq(127))},
			{"smallest size of two bytes", raw(seq(128)), wire([]byte{0x80, 0x01}, seq(128))},
			{"largest size of two bytes", raw(seq(16383)), wire([]byte{0xff, 0x7f}, seq(16383))},
			{"smallest size of three bytes", raw(seq(16384)), wire([]byte{0x80, 0x80, 0x01}, seq(16384))},
		}

		for _, tc := range mockTests() {
			tests = append(tests, test{"mock data/" + tc.name, tc.mock, tc.frame})
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				data, err := Marshal(tc.v)
				if err != nil {
					t.Fatalf("could not marshal: %v", err)
				}

				if !bytes.Equal(data, tc.want) {
					t.Errorf("unexpected data marshaled:\nwant %x\ngot  %x", tc.want, data)
				}

				// The data is the Size() bytes of the encoding and the bytes of
				// that size, which is not counted in it.
				size := tc.v.Size()
				if want := wantUvarintLen(uint64(size)) + size; want != len(data) {
					t.Errorf("expected %d bytes for a Size() of %d to be marshaled, got %d", want, size, len(data))
				}
			})
		}
	})

	// Size() is written to the frame before the value is encoded, so the frame
	// would not be the size that it says it is if Encode wrote any other number
	// of bytes: that is an error and not a corrupt frame.
	t.Run("size mismatch", func(t *testing.T) {
		tc := newMockTest("", shuffledOrder, fullMock, zeroMock)

		sizes := []int{
			0, 1, smallBufferSize, len(tc.wire) - 1, len(tc.wire) + 1, 2 * len(tc.wire), 1 << 16,
			// The length of the frame, and negative sizes whose uvarint is so long
			// that the size and the length of its uvarint add up to a positive size.
			len(tc.frame), -1, -10, -11, -len(tc.wire), math.MinInt,
		}

		for _, size := range sizes {
			t.Run(fmt.Sprintf("size=%d", size), func(t *testing.T) {
				var (
					data []byte
					err  error
				)

				if r := catch(func() { data, err = Marshal(sized{Encodable: tc.mock, size: size}) }); r != nil {
					t.Fatalf("unexpected panic: %v", r)
				}

				if !errors.Is(err, ErrSizeMismatch) {
					t.Errorf("unexpected error: want %v, got %v", ErrSizeMismatch, err)
				}

				if data != nil {
					t.Errorf("expected no data to be returned with an error, got %x", data)
				}
			})
		}

		t.Run("exact size", func(t *testing.T) {
			data, err := Marshal(sized{Encodable: tc.mock, size: len(tc.wire)})
			if err != nil {
				t.Fatalf("could not marshal: %v", err)
			}

			if !bytes.Equal(data, tc.frame) {
				t.Errorf("unexpected data marshaled:\nwant %x\ngot  %x", tc.frame, data)
			}
		})

		t.Run("nothing encoded", func(t *testing.T) {
			// A mock without an order has a size but does not encode any fields.
			data, err := Marshal(&MockData{})
			if !errors.Is(err, ErrSizeMismatch) {
				t.Errorf("unexpected error: want %v, got %v", ErrSizeMismatch, err)
			}

			if data != nil {
				t.Errorf("expected no data to be returned with an error, got %x", data)
			}
		})
	})

	t.Run("encode error", func(t *testing.T) {
		// The error is returned after the fields of the parent have been encoded.
		nested, _ := fullMock()
		nested.order = naturalOrder
		nested.F14 = &MockData{F13: time.Unix(0, 0), order: naturalOrder}

		tests := []struct {
			name string
			v    Encodable
			want error
		}{
			{"first field", &MockData{F13: time.Unix(0, 0), order: []int{13}}, ErrUnrepresentableTime},
			{"after bytes are encoded", failing{}, errTestEncode},
			{"nested struct", nested, ErrUnrepresentableTime},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				data, err := Marshal(tc.v)
				if !errors.Is(err, tc.want) {
					t.Errorf("unexpected error: want %v, got %v", tc.want, err)
				}

				// The bytes encoded before the error are not returned.
				if data != nil {
					t.Errorf("expected no data to be returned with an error, got %x", data)
				}
			})
		}
	})

	// Every call encodes into a buffer of its own, unlike Encoder.Bytes whose
	// data is only valid until the encoder is written to again.
	t.Run("data is not reused", func(t *testing.T) {
		tc := newMockTest("", naturalOrder, fullMock)

		first, err := Marshal(tc.mock)
		if err != nil {
			t.Fatalf("could not marshal: %v", err)
		}

		second, err := Marshal(tc.mock)
		if err != nil {
			t.Fatalf("could not marshal: %v", err)
		}

		if !bytes.Equal(first, tc.frame) {
			t.Errorf("data was modified by the next call to marshal:\nwant %x\ngot  %x", tc.frame, first)
		}

		for i := range first {
			first[i] = 0xff
		}

		if !bytes.Equal(second, tc.frame) {
			t.Errorf("data was modified by writing to earlier data:\nwant %x\ngot  %x", tc.frame, second)
		}
	})
}

func TestAppend(t *testing.T) {
	// The destinations that a value is appended to, each of which is made anew
	// for every test because a value is written into its capacity.
	destinations := []struct {
		name string
		dst  func() []byte
	}{
		{"nil", func() []byte { return nil }},
		{"empty", func() []byte { return []byte{} }},
		{"empty with capacity", func() []byte { return make([]byte, 0, 1024) }},
		{"data", func() []byte { return slices.Clip([]byte{0xa0, 0xa1, 0xa2}) }},
		{"data with capacity", func() []byte { return append(make([]byte, 0, 1024), 0xa0, 0xa1, 0xa2) }},
		{"data with a byte of capacity", func() []byte { return append(make([]byte, 0, 4), 0xa0, 0xa1, 0xa2) }},
	}

	// The data that is marshaled for the value is appended to the destination,
	// whose bytes are kept, and is written into its capacity if it fits.
	t.Run("wire format", func(t *testing.T) {
		type test struct {
			name string
			v    Encodable
			want []byte
		}

		tests := []test{
			{"pointer receiver", &person{id: 300, name: "ada"}, []byte{0x06, 0xac, 0x02, 0x03, 'a', 'd', 'a'}},
			{"value receiver", flag(0x2a), []byte{0x01, 0x2a}},
			{"no fields", empty{}, []byte{0x00}},
			{"larger than a pooled encoder", raw(seq(maxPooledEncoder)), framed(seq(maxPooledEncoder))},
		}

		for _, tc := range mockTests() {
			tests = append(tests, test{"mock data/" + tc.name, tc.mock, tc.frame})
		}

		for _, tc := range tests {
			for _, dest := range destinations {
				t.Run(tc.name+"/"+dest.name, func(t *testing.T) {
					var (
						dst  = dest.dst()
						orig = bytes.Clone(dst)
						want = wire(orig, tc.want)
					)

					out, err := Append(dst, tc.v)
					if err != nil {
						t.Fatalf("could not append: %v", err)
					}

					if !bytes.Equal(out, want) {
						t.Errorf("unexpected data appended:\nwant %x\ngot  %x", want, out)
					}

					if !bytes.Equal(dst, orig) {
						t.Errorf("destination was modified:\nwant %x\ngot  %x", orig, dst)
					}

					// As with append, the destination is extended in place when
					// it has the capacity and is otherwise copied.
					fits := cap(dst)-len(dst) >= len(tc.want)
					if inPlace := cap(dst) > 0 && &out[:1][0] == &dst[:1][0]; inPlace != fits {
						t.Errorf("expected the destination to be extended in place only if the frame fits (%t), got %t", fits, inPlace)
					}

					data, err := Marshal(tc.v)
					if err != nil {
						t.Fatalf("could not marshal: %v", err)
					}

					if !bytes.Equal(out[len(orig):], data) {
						t.Errorf("expected the data that is marshaled to be appended:\nwant %x\ngot  %x", data, out[len(orig):])
					}
				})
			}
		}
	})

	// Values are appended one after another to the slice that was returned for
	// the value before, which is then a stream of frames that can be read.
	t.Run("sequence", func(t *testing.T) {
		var (
			buf   []byte
			want  []byte
			err   error
			tests = mockTests()
		)

		for _, tc := range tests {
			if buf, err = Append(buf, tc.mock); err != nil {
				t.Fatalf("could not append %s: %v", tc.name, err)
			}
			want = append(want, tc.frame...)
		}

		if !bytes.Equal(buf, want) {
			t.Fatalf("unexpected data appended:\nwant %x\ngot  %x", want, buf)
		}

		reader := bytes.NewReader(buf)
		for _, tc := range tests {
			got := &MockData{order: tc.mock.order}
			if _, err = ReadFrom(reader, got); err != nil {
				t.Fatalf("could not read %s: %v", tc.name, err)
			}

			if !reflect.DeepEqual(got, tc.mock) {
				t.Errorf("unexpected mock data read for %s:\nwant %+v\ngot  %+v", tc.name, tc.mock, got)
			}
		}

		if reader.Len() != 0 {
			t.Errorf("expected all of the data to be read, got %d bytes left", reader.Len())
		}
	})

	// A buffer is reused by appending to it from its start: every value is
	// written over the one before it without the buffer being allocated again.
	t.Run("reuse", func(t *testing.T) {
		buf := make([]byte, 0, 1024)
		for _, tc := range mockTests() {
			out, err := Append(buf[:0], tc.mock)
			if err != nil {
				t.Fatalf("could not append %s: %v", tc.name, err)
			}

			if !bytes.Equal(out, tc.frame) {
				t.Errorf("unexpected data appended for %s:\nwant %x\ngot  %x", tc.name, tc.frame, out)
			}

			if &out[0] != &buf[:1][0] || cap(out) != cap(buf) {
				t.Errorf("expected the buffer to be reused for %s, got a buffer of %d bytes", tc.name, cap(out))
			}

			got := &MockData{order: tc.mock.order}
			if err = Unmarshal(out, got); err != nil {
				t.Fatalf("could not unmarshal %s: %v", tc.name, err)
			}

			if !reflect.DeepEqual(got, tc.mock) {
				t.Errorf("unexpected mock data unmarshaled for %s:\nwant %+v\ngot  %+v", tc.name, tc.mock, got)
			}
		}
	})

	// Nothing is returned for a value that cannot be encoded and the bytes of
	// the destination are not modified. The encoder that is pooled is not left
	// with the destination or with the bytes that were encoded before the error:
	// the values that are appended and written after it are their frames.
	t.Run("encode error", func(t *testing.T) {
		nested, _ := fullMock()
		nested.order = naturalOrder
		nested.F14 = &MockData{F13: time.Unix(0, 0), order: naturalOrder}

		next := newMockTest("", shuffledOrder, fullMock, zeroMock)

		tests := []struct {
			name string
			v    Encodable
			want error
		}{
			{"first field", &MockData{F13: time.Unix(0, 0), order: []int{13}}, ErrUnrepresentableTime},
			{"after bytes are encoded", failing{}, errTestEncode},
			{"nested struct", nested, ErrUnrepresentableTime},
			{"size too small", sized{Encodable: next.mock, size: len(next.wire) - 1}, ErrSizeMismatch},
			{"size too large", sized{Encodable: next.mock, size: len(next.wire) + 1}, ErrSizeMismatch},
			{"size of the destination and the frame", sized{Encodable: next.mock, size: len(next.wire) + 3}, ErrSizeMismatch},
			{"negative size", sized{Encodable: next.mock, size: -1}, ErrSizeMismatch},
			{"nothing encoded", &MockData{}, ErrSizeMismatch},
		}

		for _, tc := range tests {
			for _, dest := range destinations {
				t.Run(tc.name+"/"+dest.name, func(t *testing.T) {
					// An encoder is not always reused, so try more than once.
					for range 4 {
						var (
							dst  = dest.dst()
							orig = bytes.Clone(dst)
						)

						out, err := Append(dst, tc.v)
						if !errors.Is(err, tc.want) {
							t.Fatalf("unexpected error: want %v, got %v", tc.want, err)
						}

						if out != nil {
							t.Fatalf("expected no data to be returned with an error, got %x", out)
						}

						if !bytes.Equal(dst, orig) {
							t.Fatalf("destination was modified:\nwant %x\ngot  %x", orig, dst)
						}

						var w bytes.Buffer
						if _, err = WriteTo(&w, next.mock); err != nil {
							t.Fatalf("could not write after an error: %v", err)
						}

						if !bytes.Equal(w.Bytes(), next.frame) {
							t.Fatalf("unexpected data written after an error:\nwant %x\ngot  %x", next.frame, w.Bytes())
						}

						if out, err = Append(dst, next.mock); err != nil {
							t.Fatalf("could not append after an error: %v", err)
						}

						if want := wire(orig, next.frame); !bytes.Equal(out, want) {
							t.Fatalf("unexpected data appended after an error:\nwant %x\ngot  %x", want, out)
						}
					}
				})
			}
		}
	})

	// The data that is returned belongs to the caller: it is not the buffer of
	// the pooled encoder, so it is not modified by the values that are appended,
	// marshaled and written after it.
	t.Run("data is not retained", func(t *testing.T) {
		var (
			tc    = newMockTest("", naturalOrder, fullMock)
			other = newMockTest("", reversedOrder, zeroMock, fullMock)
		)

		for _, dest := range destinations {
			t.Run(dest.name, func(t *testing.T) {
				var (
					dst  = dest.dst()
					want = wire(dst, tc.frame)
				)

				out, err := Append(dst, tc.mock)
				if err != nil {
					t.Fatalf("could not append: %v", err)
				}

				for range 4 {
					if _, err = WriteTo(io.Discard, other.mock); err != nil {
						t.Fatalf("could not write: %v", err)
					}

					if _, err = Append(nil, other.mock); err != nil {
						t.Fatalf("could not append: %v", err)
					}

					if _, err = Marshal(other.mock); err != nil {
						t.Fatalf("could not marshal: %v", err)
					}
				}

				if !bytes.Equal(out, want) {
					t.Errorf("data was modified by the values encoded after it:\nwant %x\ngot  %x", want, out)
				}
			})
		}
	})

	// The encoder is pooled and the value is encoded into the destination, so
	// nothing is allocated to append a value that is passed as a pointer to a
	// buffer that has the capacity for it. Without a destination, as a value is
	// marshaled, the data is the only allocation.
	t.Run("allocations", func(t *testing.T) {
		if raceEnabled {
			t.Skip("a sync.Pool drops items at random when the race detector is enabled")
		}

		tests := []struct {
			name string
			v    Encodable
		}{
			{"counters", &counters{id: ulid.Make(), term: 7, index: 1 << 40, live: true}},
			{"person", &person{id: 300, name: "ada"}},
			{"mock data", newMockTest("", naturalOrder, fullMock, zeroMock).mock},
			{"typical mock data", benchMock(528, 21, 8)},
			{"large mock data", benchMock(1024, 42, 12)},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				buf := make([]byte, 0, 8192)
				reused := testing.AllocsPerRun(100, func() {
					if _, err := Append(buf[:0], tc.v); err != nil {
						t.Fatalf("could not append: %v", err)
					}
				})

				if reused != 0 {
					t.Errorf("expected no allocations to append a value to a reused buffer, got %v", reused)
				}

				appended := testing.AllocsPerRun(100, func() {
					if _, err := Append(nil, tc.v); err != nil {
						t.Fatalf("could not append: %v", err)
					}
				})

				marshaled := testing.AllocsPerRun(100, func() {
					if _, err := Marshal(tc.v); err != nil {
						t.Fatalf("could not marshal: %v", err)
					}
				})

				if appended != 1 || marshaled != 1 {
					t.Errorf("expected one allocation for the data, got %v to append and %v to marshal", appended, marshaled)
				}
			})
		}
	})
}

// The errors of the encoding of the fields that are listed, which are decoded by
// a mock with those fields as its order. Unmarshal and ReadFrom must both return
// the error for the frame of the encoding, except that ReadFrom returns
// io.ErrUnexpectedEOF instead of io.EOF.
var mockDecodeErrors = []struct {
	name  string
	order []int
	data  []byte
	want  error
}{
	{"no fields encoded", []int{1}, nil, io.EOF},
	{"frame without a length", []int{1}, []byte{0x80}, ErrNoLength},
	{"frame longer than the data", []int{1}, []byte{0x03, 'a', 'b'}, io.ErrUnexpectedEOF},
	{"string longer than the data", []int{2}, []byte{0x03, 'a', 'b'}, io.ErrUnexpectedEOF},
	{"string slice without its last string", []int{3}, []byte{0x02, 0x01, 'a'}, io.EOF},
	{"byte without data", []int{6, 4}, []byte{0x07}, io.EOF},
	{"invalid bool", []int{5}, []byte{0x02}, ErrParseBoolean},
	{"unterminated uint32", []int{7}, []byte{0xff}, ErrParseVarInt},
	{"uint32 over 32 bits", []int{7}, []byte{0x80, 0x80, 0x80, 0x80, 0x10}, ErrParseVarInt},
	{"unterminated uint64", []int{8}, []byte{0xff, 0xff}, ErrParseVarInt},
	{"unterminated int64", []int{9}, []byte{0xff, 0xff, 0xff}, ErrParseVarInt},
	{"short fixed bytes", []int{10}, seq(63), io.ErrUnexpectedEOF},
	{"short ulid", []int{11}, seq(15), io.ErrUnexpectedEOF},
	{"short uuid", []int{12}, seq(15), io.ErrUnexpectedEOF},
	{"unterminated time", []int{13}, []byte{0x80}, ErrParseVarInt},
	{"invalid struct marker", []int{14}, []byte{0x02}, ErrParseBoolean},
	{"nested struct", []int{5, 14}, []byte{0x01, 0x01, 0x02}, ErrParseBoolean},
	{"after fields are decoded", []int{4, 2, 5}, []byte{0x7f, 0x01, 'a', 0x02}, ErrParseBoolean},
	{"byte after the last field", []int{4, 5}, []byte{0x7f, 0x01, 0x00}, ErrTrailingData},
	{"byte after a nil struct", []int{14}, []byte{0x00, 0x00}, ErrTrailingData},
	{"data without fields to decode", nil, []byte{0x00}, ErrTrailingData},
}

func TestUnmarshal(t *testing.T) {
	t.Run("wire format", func(t *testing.T) {
		for _, tc := range mockTests() {
			t.Run(tc.name, func(t *testing.T) {
				got := &MockData{order: tc.mock.order}
				if err := Unmarshal(tc.frame, got); err != nil {
					t.Fatalf("could not unmarshal: %v", err)
				}

				if !reflect.DeepEqual(got, tc.mock) {
					t.Errorf("unexpected mock data unmarshaled:\nwant %+v\ngot  %+v", tc.mock, got)
				}
			})
		}

		t.Run("no fields", func(t *testing.T) {
			if err := Unmarshal([]byte{0x00}, empty{}); err != nil {
				t.Errorf("could not unmarshal: %v", err)
			}
		})

		// The size need not be encoded in as few bytes as the encoder writes.
		t.Run("size longer than it needs to be", func(t *testing.T) {
			got := &person{}
			if err := Unmarshal([]byte{0x84, 0x80, 0x00, 0x07, 0x02, 'a', 'b'}, got); err != nil {
				t.Fatalf("could not unmarshal: %v", err)
			}

			if want := (person{id: 7, name: "ab"}); *got != want {
				t.Errorf("unexpected person unmarshaled: want %+v, got %+v", want, *got)
			}
		})
	})

	// The size of the frame must be exactly the number of bytes that follow it.
	t.Run("size error", func(t *testing.T) {
		tests := []struct {
			name string
			data []byte
			want error
		}{
			{"no data", nil, io.EOF},
			{"unterminated size", []byte{0x80}, ErrParseVarInt},
			{"unterminated size of nine bytes", fill(0xff, 9), ErrParseVarInt},
			{"size over 64 bits", wire(fill(0xff, 9), []byte{0x02, 0x7f}), ErrParseVarInt},
			{"size of eleven bytes", wire(fill(0x80, 10), []byte{0x01, 0x7f}), ErrParseVarInt},
			{"size without data", []byte{0x01}, io.ErrUnexpectedEOF},
			{"one byte longer than the data", []byte{0x02, 0x7f}, io.ErrUnexpectedEOF},
			{"one byte shorter than the data", []byte{0x01, 0x7f, 0x7f}, ErrTrailingData},
			{"zero with data", []byte{0x00, 0x7f}, ErrTrailingData},

			// Sizes that are negative or truncated when they are converted to an
			// int must not be mistaken for the length of the data.
			{"max int64", wire(fill(0xff, 8), []byte{0x7f, 0x7f}), io.ErrUnexpectedEOF},
			{"max int64 plus one", wire(fill(0x80, 9), []byte{0x01, 0x7f}), io.ErrUnexpectedEOF},
			{"max uint64", wire(fill(0xff, 9), []byte{0x01, 0x7f}), io.ErrUnexpectedEOF},
			{"max uint32 plus two", []byte{0x81, 0x80, 0x80, 0x80, 0x10, 0x7f}, io.ErrUnexpectedEOF},
			{"max uint64 for no data", wire(fill(0xff, 9), []byte{0x01}), io.ErrUnexpectedEOF},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				// The mock decodes the byte that follows the size in these tests.
				mock := &MockData{order: []int{4}}
				err := Unmarshal(slices.Clip(tc.data), mock)
				if !errors.Is(err, tc.want) {
					t.Errorf("unexpected error: want %v, got %v", tc.want, err)
				}

				// The size is checked before any of the frame is decoded.
				if mock.F4 != 0 {
					t.Errorf("expected nothing to be decoded, got %#x", mock.F4)
				}
			})
		}
	})

	// The mock decodes only the fields in its order, so the data of each test
	// is the frame of the encoding of the fields that are listed.
	t.Run("decode error", func(t *testing.T) {
		for _, tc := range mockDecodeErrors {
			t.Run(tc.name, func(t *testing.T) {
				err := Unmarshal(slices.Clip(framed(tc.data)), &MockData{order: tc.order})
				if !errors.Is(err, tc.want) {
					t.Errorf("unexpected error: want %v, got %v", tc.want, err)
				}
			})
		}
	})

	// Every prefix of a frame is missing data, so unmarshaling it must be an
	// error and never a panic or a partial success: there is no data, the size
	// is unterminated, or the size is longer than the data that follows it.
	t.Run("truncated", func(t *testing.T) {
		for _, tc := range mockTests() {
			t.Run(tc.name, func(t *testing.T) {
				header := len(tc.frame) - len(tc.wire)
				for n := range len(tc.frame) {
					want := io.ErrUnexpectedEOF
					switch {
					case n == 0:
						want = io.EOF
					case n < header:
						want = ErrParseVarInt
					}

					// The capacity is limited to the prefix so that reading past
					// the end of it panics instead of reading the rest of the data.
					err := Unmarshal(tc.frame[:n:n], &MockData{order: tc.mock.order})
					if !errors.Is(err, want) {
						t.Errorf("expected %v for the first %d of %d bytes, got %v", want, n, len(tc.frame), err)
					}
				}
			})
		}
	})

	// The frame of every prefix of an encoding is the size that it says it is
	// but is missing data that the mock decodes, which must also be an error.
	t.Run("truncated encoding", func(t *testing.T) {
		truncated := []error{io.EOF, io.ErrUnexpectedEOF, ErrNoLength, ErrParseVarInt}

		for _, tc := range mockTests() {
			t.Run(tc.name, func(t *testing.T) {
				for n := range len(tc.wire) {
					err := Unmarshal(slices.Clip(framed(tc.wire[:n])), &MockData{order: tc.mock.order})

					if !slices.ContainsFunc(truncated, func(target error) bool { return errors.Is(err, target) }) {
						t.Errorf("expected an error for the first %d of %d bytes, got %v", n, len(tc.wire), err)
					}
				}
			})
		}
	})

	// The data must be exactly one frame of exactly one encoding: bytes that
	// follow the frame or the encoding inside of it are an error and are not
	// ignored, even when they are a frame or an encoding themselves.
	t.Run("trailing data", func(t *testing.T) {
		for _, tc := range mockTests() {
			t.Run(tc.name, func(t *testing.T) {
				for _, trailing := range [][]byte{{0x00}, {0xff}, seq(300), tc.wire, tc.frame} {
					data := wire(tc.frame, trailing)
					err := Unmarshal(data, &MockData{order: tc.mock.order})
					if !errors.Is(err, ErrTrailingData) {
						t.Errorf("expected ErrTrailingData for %d bytes after the frame, got %v", len(trailing), err)
					}

					data = framed(wire(tc.wire, trailing))
					err = Unmarshal(data, &MockData{order: tc.mock.order})
					if !errors.Is(err, ErrTrailingData) {
						t.Errorf("expected ErrTrailingData for %d bytes after the encoding, got %v", len(trailing), err)
					}
				}
			})
		}
	})

	// The data can be reused by the caller once it is unmarshaled: it is not
	// modified and the mock data does not refer to it.
	t.Run("data is not retained", func(t *testing.T) {
		for _, tc := range mockTests() {
			t.Run(tc.name, func(t *testing.T) {
				data := bytes.Clone(tc.frame)
				got := &MockData{order: tc.mock.order}
				if err := Unmarshal(data, got); err != nil {
					t.Fatalf("could not unmarshal: %v", err)
				}

				if !bytes.Equal(data, tc.frame) {
					t.Errorf("data was modified by unmarshal:\nwant %x\ngot  %x", tc.frame, data)
				}

				for i := range data {
					data[i] = 0xff
				}

				if !reflect.DeepEqual(got, tc.mock) {
					t.Errorf("mock data was modified by writing to the data:\nwant %+v\ngot  %+v", tc.mock, got)
				}
			})
		}
	})

	// The data is decoded by a pooled decoder, so the only allocations are those
	// of the value that is decoded, of which the counters have none.
	t.Run("does not allocate", func(t *testing.T) {
		if raceEnabled {
			t.Skip("a sync.Pool drops items at random when the race detector is enabled")
		}

		want := &counters{id: ulid.Make(), term: 7, index: 1 << 40, live: true}
		frame, err := Marshal(want)
		if err != nil {
			t.Fatalf("could not marshal: %v", err)
		}

		got := &counters{}
		allocs := testing.AllocsPerRun(100, func() {
			if err := Unmarshal(frame, got); err != nil {
				t.Fatalf("could not unmarshal: %v", err)
			}
		})

		if allocs != 0 {
			t.Errorf("expected no allocations to unmarshal a value, got %v", allocs)
		}

		if *got != *want {
			t.Errorf("unexpected counters unmarshaled: want %+v, got %+v", *want, *got)
		}

		// An error is returned without an allocation too.
		allocs = testing.AllocsPerRun(100, func() {
			if err := Unmarshal(frame[:len(frame)-1], got); !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("unexpected error: want %v, got %v", io.ErrUnexpectedEOF, err)
			}
		})

		if allocs != 0 {
			t.Errorf("expected no allocations for data that cannot be unmarshaled, got %v", allocs)
		}
	})

	// A value that unmarshals another value while it is decoded has its own
	// decoder, so the rest of it is decoded from where it was before.
	t.Run("nested", func(t *testing.T) {
		inner, err := Marshal(&person{id: 7, name: "ab"})
		if err != nil {
			t.Fatalf("could not marshal: %v", err)
		}

		// The outer value is a byte, the frame of a person and a byte.
		got := &envelope{}
		if err := Unmarshal(framed(wire([]byte{0x2a}, framed(inner), []byte{0x2b})), got); err != nil {
			t.Fatalf("could not unmarshal: %v", err)
		}

		if want := (envelope{first: 0x2a, person: person{id: 7, name: "ab"}, last: 0x2b}); *got != want {
			t.Errorf("unexpected envelope unmarshaled: want %+v, got %+v", want, *got)
		}
	})

	// The decoder is returned to the pool when the value cannot be decoded, and
	// the values that are unmarshaled after it are not decoded from its data.
	t.Run("after an error", func(t *testing.T) {
		for range 16 {
			if err := Unmarshal(framed(fill(0xff, 8)), rejecting{}); !errors.Is(err, errTestDecode) {
				t.Fatalf("unexpected error: want %v, got %v", errTestDecode, err)
			}

			got := &person{}
			if err := Unmarshal([]byte{0x04, 0x07, 0x02, 'a', 'b'}, got); err != nil {
				t.Fatalf("could not unmarshal: %v", err)
			}

			if want := (person{id: 7, name: "ab"}); *got != want {
				t.Fatalf("unexpected person unmarshaled: want %+v, got %+v", want, *got)
			}
		}
	})
}

// envelope is a Decodable that unmarshals the person that it holds from a frame
// between its two bytes, with Unmarshal, while it is being unmarshaled itself.
type envelope struct {
	first  byte
	person person
	last   byte
}

func (v *envelope) Decode(d *Decoder) (err error) {
	if v.first, err = d.DecodeByte(); err != nil {
		return err
	}

	var frame []byte
	if frame, err = d.Decode(); err != nil {
		return err
	}

	if err = Unmarshal(frame, &v.person); err != nil {
		return err
	}

	v.last, err = d.DecodeByte()
	return err
}

// Random mock data structs, whose fields are encoded in a random order, must be
// marshaled to a frame of exactly Size() bytes and unmarshaled as the same struct.
func TestMarshalUnmarshal(t *testing.T) {
	for range 256 {
		want := randomMockData()

		data, err := Marshal(want)
		if err != nil {
			t.Fatalf("could not marshal %+v: %v", want, err)
		}

		if size := want.Size(); wantUvarintLen(uint64(size))+size != len(data) {
			t.Fatalf("expected %d bytes to be the frame of the Size() bytes marshaled, got a size of %d for %+v", len(data), size, want)
		}

		got := &MockData{order: want.order}
		if err = Unmarshal(data, got); err != nil {
			t.Fatalf("could not unmarshal %+v from %x: %v", want, data, err)
		}

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected mock data unmarshaled from %x:\nwant %+v\ngot  %+v", data, want, got)
		}
	}
}

// Unmarshals the data into a mock data struct whose fields are in an order that
// is chosen by the seed. Data that is malformed must return an error without a
// panic, and no data may be modified. Data that is unmarshaled must not be
// unmarshaled when a byte follows it, and must be marshaled again to a frame of
// exactly Size() bytes that is unmarshaled as the same mock data struct; those
// bytes may differ from the data, which need not be encoded as the encoder
// writes it (a varint may be longer than it needs to be).
//
// Reading the data from a reader must agree with unmarshaling it: data that is
// unmarshaled is read as the same mock data struct, and data that is read is
// either unmarshaled or is a frame that is followed by more data, which is not
// read. A frame is never read in proportion to a size that it does not have.
func FuzzMarshalUnmarshal(f *testing.F) {
	// The fixed mocks, each encoded in the order of a different seed, and the
	// first half of each encoding.
	for seed, tc := range mockTests() {
		order := fuzzOrder(uint64(seed))
		for m := tc.mock; m != nil; m = m.F14 {
			m.order = order
		}

		data, err := Marshal(tc.mock)
		if err != nil {
			f.Fatalf("could not marshal seed %d: %v", seed, err)
		}

		f.Add(data, uint64(seed))
		f.Add(data[:len(data)/2], uint64(seed))
	}

	// Lengths that are longer than the data, bools that are neither true nor
	// false and varints that do not end.
	f.Add([]byte{}, uint64(0))
	f.Add(fill(0xff, 256), uint64(1))
	f.Add(fill(0x80, 256), uint64(2))
	f.Add(fill(0x7f, 256), uint64(3))

	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		var (
			order = fuzzOrder(seed)
			orig  = bytes.Clone(data)
			mock  = &MockData{order: order}
		)

		// The capacity is limited to the data so that reading past the end of
		// it panics instead of reading bytes that are not part of it.
		err := Unmarshal(slices.Clip(data), mock)
		if !bytes.Equal(data, orig) {
			t.Fatalf("data was modified by unmarshal:\nwant %x\ngot  %x", orig, data)
		}

		var (
			reader  = &meteredReader{r: bytes.NewReader(orig)}
			read    = &MockData{order: order}
			n, rerr = ReadFrom(reader, read)
		)

		if n != int64(reader.read) || reader.overread {
			t.Fatalf("expected %d bytes read in chunks of the data received, got %d with a read of %d bytes", reader.read, n, reader.largest)
		}

		switch {
		case err == nil:
			if rerr != nil || n != int64(len(orig)) || !reflect.DeepEqual(read, mock) {
				t.Fatalf("data %x was unmarshaled but not read (%d bytes, %v):\nwant %+v\ngot  %+v", orig, n, rerr, mock, read)
			}
		case rerr == nil:
			// The frame was read without the data that follows it.
			if !errors.Is(err, ErrTrailingData) || n >= int64(len(orig)) {
				t.Fatalf("data %x was read (%d bytes) but not unmarshaled: %v", orig, n, err)
			}

			if err = Unmarshal(orig[:n:n], &MockData{order: order}); err != nil {
				t.Fatalf("frame %x was read but not unmarshaled: %v", orig[:n], err)
			}
		case rerr == io.EOF && len(orig) > 0:
			t.Fatalf("unexpected io.EOF after %d bytes were read from %x", n, orig)
		}

		if err != nil {
			return
		}

		// All of the data was decoded, so one more byte must be trailing data.
		if err = Unmarshal(append(orig, 0x00), &MockData{order: order}); !errors.Is(err, ErrTrailingData) {
			t.Fatalf("expected ErrTrailingData for a byte after %x, got %v", data, err)
		}

		out, err := Marshal(mock)
		if err != nil {
			t.Fatalf("could not marshal the mock data unmarshaled from %x: %v", data, err)
		}

		if size := mock.Size(); wantUvarintLen(uint64(size))+size != len(out) {
			t.Fatalf("expected %d bytes to be the frame of the Size() bytes marshaled, got a size of %d", len(out), size)
		}

		got := &MockData{order: order}
		if err = Unmarshal(out, got); err != nil {
			t.Fatalf("could not unmarshal the marshaled data %x: %v", out, err)
		}

		if !reflect.DeepEqual(got, mock) {
			t.Fatalf("unexpected mock data unmarshaled from %x:\nwant %+v\ngot  %+v", out, mock, got)
		}
	})
}

//============================================================================
// Test Writing and Reading Frames
//============================================================================

func TestWriteTo(t *testing.T) {
	// The bytes written are the bytes that are marshaled: the size of the encoding
	// and then the encoding, in a single call to Write.
	t.Run("wire format", func(t *testing.T) {
		type test struct {
			name string
			v    Encodable
			want []byte
		}

		tests := []test{
			{"pointer receiver", &person{id: 300, name: "ada"}, []byte{0x06, 0xac, 0x02, 0x03, 'a', 'd', 'a'}},
			{"value receiver", flag(0x2a), []byte{0x01, 0x2a}},
			{"slice", blob("ab"), []byte{0x03, 0x02, 'a', 'b'}},
			{"no fields", empty{}, []byte{0x00}},
			{"largest size of one byte", raw(seq(127)), wire([]byte{0x7f}, seq(127))},
			{"smallest size of two bytes", raw(seq(128)), wire([]byte{0x80, 0x01}, seq(128))},
			{"largest pooled encoder", raw(seq(maxPooledEncoder - 3)), framed(seq(maxPooledEncoder - 3))},
			{"larger than a pooled encoder", raw(seq(maxPooledEncoder)), framed(seq(maxPooledEncoder))},
			{"many times a pooled encoder", raw(seq(1 << 20)), framed(seq(1 << 20))},
		}

		for _, tc := range mockTests() {
			tests = append(tests, test{"mock data/" + tc.name, tc.mock, tc.frame})
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				// Write twice: the second value is written by a reused encoder.
				for range 2 {
					w := &failWriter{limit: math.MaxInt}
					n, err := WriteTo(w, tc.v)
					if err != nil {
						t.Fatalf("could not write: %v", err)
					}

					if n != int64(len(tc.want)) {
						t.Errorf("unexpected number of bytes written: want %d, got %d", len(tc.want), n)
					}

					if !bytes.Equal(w.buf.Bytes(), tc.want) {
						t.Errorf("unexpected data written:\nwant %x\ngot  %x", tc.want, w.buf.Bytes())
					}

					if w.calls != 1 {
						t.Errorf("expected the frame to be written in one call to Write, got %d", w.calls)
					}
				}

				data, err := Marshal(tc.v)
				if err != nil {
					t.Fatalf("could not marshal: %v", err)
				}

				if !bytes.Equal(data, tc.want) {
					t.Errorf("unexpected data marshaled:\nwant %x\ngot  %x", tc.want, data)
				}
			})
		}
	})

	// Values that are written one after another are the frames of each of them:
	// nothing of a value is left in the encoder for the next one.
	t.Run("sequence", func(t *testing.T) {
		var (
			buf  bytes.Buffer
			want []byte
		)

		for range 3 {
			for _, tc := range mockTests() {
				n, err := WriteTo(&buf, tc.mock)
				if err != nil {
					t.Fatalf("could not write %s: %v", tc.name, err)
				}

				if n != int64(len(tc.frame)) {
					t.Errorf("unexpected number of bytes written for %s: want %d, got %d", tc.name, len(tc.frame), n)
				}
				want = append(want, tc.frame...)
			}
		}

		if !bytes.Equal(buf.Bytes(), want) {
			t.Errorf("unexpected data written:\nwant %x\ngot  %x", want, buf.Bytes())
		}
	})

	// Nothing is written for a value that cannot be encoded, and the bytes that
	// were encoded before the error are not written with the next value, which
	// is encoded by the same encoder.
	t.Run("encode error", func(t *testing.T) {
		nested, _ := fullMock()
		nested.order = naturalOrder
		nested.F14 = &MockData{F13: time.Unix(0, 0), order: naturalOrder}

		next := newMockTest("", shuffledOrder, fullMock, zeroMock)

		tests := []struct {
			name string
			v    Encodable
			want error
		}{
			{"first field", &MockData{F13: time.Unix(0, 0), order: []int{13}}, ErrUnrepresentableTime},
			{"after bytes are encoded", failing{}, errTestEncode},
			{"nested struct", nested, ErrUnrepresentableTime},
			{"size too small", sized{Encodable: next.mock, size: len(next.wire) - 1}, ErrSizeMismatch},
			{"size too large", sized{Encodable: next.mock, size: len(next.wire) + 1}, ErrSizeMismatch},
			{"negative size", sized{Encodable: next.mock, size: -1}, ErrSizeMismatch},
			{"nothing encoded", &MockData{}, ErrSizeMismatch},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				// An encoder is not always reused, so try more than once.
				for range 8 {
					w := &failWriter{limit: math.MaxInt}
					n, err := WriteTo(w, tc.v)
					if !errors.Is(err, tc.want) {
						t.Fatalf("unexpected error: want %v, got %v", tc.want, err)
					}

					if n != 0 || w.calls != 0 {
						t.Fatalf("expected nothing to be written with an error, got %d bytes in %d writes: %x", n, w.calls, w.buf.Bytes())
					}

					if n, err = WriteTo(w, next.mock); err != nil {
						t.Fatalf("could not write after an error: %v", err)
					}

					if n != int64(len(next.frame)) || !bytes.Equal(w.buf.Bytes(), next.frame) {
						t.Fatalf("unexpected data written after an error (%d bytes):\nwant %x\ngot  %x", n, next.frame, w.buf.Bytes())
					}
				}
			})
		}
	})

	// The error of the writer is returned with the number of bytes that it wrote.
	t.Run("write error", func(t *testing.T) {
		tc := newMockTest("", naturalOrder, fullMock)
		for _, limit := range []int{0, 1, 2, len(tc.frame) / 2, len(tc.frame) - 1} {
			t.Run(fmt.Sprintf("after=%d", limit), func(t *testing.T) {
				w := &failWriter{limit: limit}
				n, err := WriteTo(w, tc.mock)
				if !errors.Is(err, errTestWrite) {
					t.Errorf("unexpected error: want %v, got %v", errTestWrite, err)
				}

				if n != int64(limit) {
					t.Errorf("unexpected number of bytes written: want %d, got %d", limit, n)
				}

				if !bytes.Equal(w.buf.Bytes(), tc.frame[:limit]) {
					t.Errorf("unexpected data written:\nwant %x\ngot  %x", tc.frame[:limit], w.buf.Bytes())
				}

				// The frame is not written again by the next value.
				var buf bytes.Buffer
				if _, err = WriteTo(&buf, tc.mock); err != nil {
					t.Fatalf("could not write after an error: %v", err)
				}

				if !bytes.Equal(buf.Bytes(), tc.frame) {
					t.Errorf("unexpected data written after an error:\nwant %x\ngot  %x", tc.frame, buf.Bytes())
				}
			})
		}
	})

	// A writer must return an error when it writes fewer bytes than it is given,
	// but one that does not must not make it appear that the frame was written.
	t.Run("short write", func(t *testing.T) {
		tc := newMockTest("", naturalOrder, fullMock)
		for _, wrote := range []int{0, 1, 2, len(tc.frame) / 2, len(tc.frame) - 1} {
			t.Run(fmt.Sprintf("wrote=%d", wrote), func(t *testing.T) {
				w := &shortWriter{limit: wrote}
				n, err := WriteTo(w, tc.mock)
				if err != io.ErrShortWrite {
					t.Errorf("unexpected error: want %v, got %v", io.ErrShortWrite, err)
				}

				if n != int64(wrote) {
					t.Errorf("unexpected number of bytes written: want %d, got %d", wrote, n)
				}

				if !bytes.Equal(w.buf.Bytes(), tc.frame[:wrote]) {
					t.Errorf("unexpected data written:\nwant %x\ngot  %x", tc.frame[:wrote], w.buf.Bytes())
				}
			})
		}

		// A writer that writes all of the frame is not a short write, and the
		// error of a writer that returns one is not replaced.
		t.Run("wrote all", func(t *testing.T) {
			w := &shortWriter{limit: len(tc.frame)}
			if n, err := WriteTo(w, tc.mock); n != int64(len(tc.frame)) || err != nil {
				t.Errorf("expected %d bytes to be written, got %d (%v)", len(tc.frame), n, err)
			}
		})

		t.Run("write error", func(t *testing.T) {
			w := &failWriter{limit: 1}
			if n, err := WriteTo(w, tc.mock); n != 1 || !errors.Is(err, errTestWrite) || errors.Is(err, io.ErrShortWrite) {
				t.Errorf("expected the error of the writer after one byte, got %d bytes (%v)", n, err)
			}
		})
	})

	// The value is encoded by a pooled encoder, so nothing is allocated to write
	// a value that is passed as a pointer once an encoder has grown to its size.
	t.Run("does not allocate", func(t *testing.T) {
		if raceEnabled {
			t.Skip("a sync.Pool drops items at random when the race detector is enabled")
		}

		tests := []struct {
			name string
			v    Encodable
		}{
			{"counters", &counters{id: ulid.Make(), term: 7, index: 1 << 40, live: true}},
			{"person", &person{id: 300, name: "ada"}},
			{"mock data", newMockTest("", naturalOrder, fullMock, zeroMock).mock},
			{"typical mock data", benchMock(528, 21, 8)},
			{"large mock data", benchMock(1024, 42, 12)},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				allocs := testing.AllocsPerRun(100, func() {
					if _, err := WriteTo(io.Discard, tc.v); err != nil {
						t.Fatalf("could not write: %v", err)
					}
				})

				if allocs != 0 {
					t.Errorf("expected no allocations to write a value, got %v", allocs)
				}
			})
		}
	})
}

func TestReadFrom(t *testing.T) {
	readers := testReaders

	t.Run("wire format", func(t *testing.T) {
		for _, tc := range mockTests() {
			for _, reader := range readers {
				t.Run(tc.name+"/"+reader.name, func(t *testing.T) {
					got := &MockData{order: tc.mock.order}
					n, err := ReadFrom(reader.wrap(bytes.NewReader(tc.frame)), got)
					if err != nil {
						t.Fatalf("could not read: %v", err)
					}

					if n != int64(len(tc.frame)) {
						t.Errorf("unexpected number of bytes read: want %d, got %d", len(tc.frame), n)
					}

					if !reflect.DeepEqual(got, tc.mock) {
						t.Errorf("unexpected mock data read:\nwant %+v\ngot  %+v", tc.mock, got)
					}
				})
			}
		}

		t.Run("no fields", func(t *testing.T) {
			n, err := ReadFrom(bytes.NewReader([]byte{0x00}), empty{})
			if n != 1 || err != nil {
				t.Errorf("expected one byte to be read, got %d (%v)", n, err)
			}
		})

		// The size need not be encoded in as few bytes as the encoder writes.
		t.Run("size longer than it needs to be", func(t *testing.T) {
			got := &person{}
			n, err := ReadFrom(bytes.NewReader([]byte{0x84, 0x80, 0x00, 0x07, 0x02, 'a', 'b'}), got)
			if n != 7 || err != nil {
				t.Fatalf("expected 7 bytes to be read, got %d (%v)", n, err)
			}

			if want := (person{id: 7, name: "ab"}); *got != want {
				t.Errorf("unexpected person read: want %+v, got %+v", want, *got)
			}
		})
	})

	// Frames are read one after another from the same reader: only the bytes of
	// a frame are read, however many bytes follow it, and io.EOF is returned
	// without reading anything once there are no more frames.
	t.Run("sequence", func(t *testing.T) {
		var (
			data  []byte
			tests = mockTests()
		)

		for _, tc := range tests {
			data = append(data, tc.frame...)
		}

		reader := &meteredReader{r: bytes.NewReader(data)}
		for _, tc := range tests {
			var (
				before = reader.read
				got    = &MockData{order: tc.mock.order}
			)

			n, err := ReadFrom(reader, got)
			if err != nil {
				t.Fatalf("could not read %s: %v", tc.name, err)
			}

			if n != int64(len(tc.frame)) || reader.read-before != len(tc.frame) {
				t.Errorf("expected the %d bytes of the frame of %s to be read, got %d of %d bytes read", len(tc.frame), tc.name, n, reader.read-before)
			}

			if !reflect.DeepEqual(got, tc.mock) {
				t.Errorf("unexpected mock data read for %s:\nwant %+v\ngot  %+v", tc.name, tc.mock, got)
			}
		}

		for range 2 {
			if n, err := ReadFrom(reader, &MockData{order: naturalOrder}); n != 0 || err != io.EOF {
				t.Errorf("expected io.EOF without any bytes read after the last frame, got %d bytes (%v)", n, err)
			}
		}
	})

	// The errors of the size of a frame are returned with the number of bytes that
	// were read to find them, before any of the value is decoded. How a frame is
	// read is tested with the frame reader in frame_test.go.
	t.Run("size error", func(t *testing.T) {
		for _, tc := range frameSizeErrors {
			for _, reader := range readers[:3] {
				t.Run(tc.name+"/"+reader.name, func(t *testing.T) {
					// The mock decodes the byte that follows the size in these tests.
					mock := &MockData{order: []int{4}}
					n, err := ReadFrom(reader.wrap(bytes.NewReader(tc.data)), mock)
					if !errors.Is(err, tc.want) {
						t.Errorf("unexpected error: want %v, got %v", tc.want, err)
					}

					if n != tc.read {
						t.Errorf("unexpected number of bytes read: want %d, got %d", tc.read, n)
					}

					if mock.F4 != 0 {
						t.Errorf("expected nothing to be decoded, got %#x", mock.F4)
					}
				})
			}
		}
	})

	// The frame of every prefix of an encoding is the size that it says it is but
	// is missing data that the mock decodes. All of the frame is read whatever
	// the error is, so the frame that follows it can still be read, and the error
	// is never io.EOF because the reader has not ended.
	t.Run("decode error", func(t *testing.T) {
		var (
			next      = &person{id: 300, name: "ada"}
			nextFrame = []byte{0x06, 0xac, 0x02, 0x03, 'a', 'd', 'a'}
		)

		check := func(t *testing.T, r *bytes.Reader, frame []byte, v Decodable, want error) {
			t.Helper()

			if want == io.EOF {
				want = io.ErrUnexpectedEOF
			}

			n, err := ReadFrom(r, v)
			if !errors.Is(err, want) || err == io.EOF {
				t.Errorf("unexpected error: want %v, got %v", want, err)
			}

			if n != int64(len(frame)) {
				t.Errorf("unexpected number of bytes read: want %d, got %d", len(frame), n)
			}

			got := &person{}
			if _, err = ReadFrom(r, got); err != nil {
				t.Fatalf("could not read the frame after an error: %v", err)
			}

			if *got != *next {
				t.Errorf("unexpected person read after an error: want %+v, got %+v", *next, *got)
			}
		}

		for _, tc := range mockDecodeErrors {
			t.Run(tc.name, func(t *testing.T) {
				frame := framed(tc.data)
				check(t, bytes.NewReader(wire(frame, nextFrame)), frame, &MockData{order: tc.order}, tc.want)
			})
		}

		t.Run("error of the value", func(t *testing.T) {
			frame := framed([]byte{0x7f, 0x7f})
			check(t, bytes.NewReader(wire(frame, nextFrame)), frame, rejecting{}, errTestDecode)
		})

		t.Run("truncated encoding", func(t *testing.T) {
			truncated := []error{io.ErrUnexpectedEOF, ErrNoLength, ErrParseVarInt}

			for _, tc := range mockTests() {
				for n := range len(tc.wire) {
					frame := framed(tc.wire[:n])
					read, err := ReadFrom(bytes.NewReader(frame), &MockData{order: tc.mock.order})

					if !slices.ContainsFunc(truncated, func(target error) bool { return errors.Is(err, target) }) {
						t.Errorf("expected an error for the first %d of %d bytes of %s, got %v", n, len(tc.wire), tc.name, err)
					}

					if read != int64(len(frame)) {
						t.Errorf("unexpected number of bytes read for the first %d bytes of %s: want %d, got %d", n, tc.name, len(frame), read)
					}
				}
			}
		})

		t.Run("trailing data", func(t *testing.T) {
			for _, tc := range mockTests() {
				for _, trailing := range [][]byte{{0x00}, {0xff}, seq(300), tc.wire, tc.frame} {
					frame := framed(wire(tc.wire, trailing))
					check(t, bytes.NewReader(wire(frame, nextFrame)), frame, &MockData{order: tc.mock.order}, ErrTrailingData)
				}
			}
		})
	})

	// Every prefix of a frame is missing data: the reader ends before the frame
	// does, which is only io.EOF when it ends before the frame begins.
	t.Run("truncated", func(t *testing.T) {
		for _, tc := range mockTests() {
			for _, reader := range readers {
				t.Run(tc.name+"/"+reader.name, func(t *testing.T) {
					for n := range len(tc.frame) {
						want := io.ErrUnexpectedEOF
						if n == 0 {
							want = io.EOF
						}

						read, err := ReadFrom(reader.wrap(bytes.NewReader(tc.frame[:n:n])), &MockData{order: tc.mock.order})
						if err != want {
							t.Errorf("expected %v for the first %d of %d bytes, got %v", want, n, len(tc.frame), err)
						}

						if read != int64(n) {
							t.Errorf("unexpected number of bytes read for the first %d bytes: want %d, got %d", n, n, read)
						}
					}
				})
			}
		}
	})

	// The error of the reader is returned with the number of bytes that were
	// read before it, wherever in the frame it is returned.
	t.Run("read error", func(t *testing.T) {
		tc := newMockTest("", naturalOrder, fullMock)
		header := len(tc.frame) - len(tc.wire)

		for _, after := range []int{0, 1, header, header + 1, len(tc.frame) / 2, len(tc.frame) - 1} {
			t.Run(fmt.Sprintf("after=%d", after), func(t *testing.T) {
				reader := io.MultiReader(bytes.NewReader(tc.frame[:after]), iotest.ErrReader(errTestRead))
				n, err := ReadFrom(reader, &MockData{order: tc.mock.order})
				if !errors.Is(err, errTestRead) {
					t.Errorf("unexpected error: want %v, got %v", errTestRead, err)
				}

				if n != int64(after) {
					t.Errorf("unexpected number of bytes read: want %d, got %d", after, n)
				}
			})
		}
	})

	// The read buffer is reused by the next frame that is read, so what is read
	// must not refer to it: neither the fixed bytes nor the frames of a value are
	// modified by the frames that are read after it.
	t.Run("data is not retained", func(t *testing.T) {
		t.Run("packet", func(t *testing.T) {
			var (
				want  = &packet{head: []byte{0x01, 0x02, 0x03, 0x04}, body: seq(300)}
				other = &packet{head: fill(0xff, 4), body: fill(0xff, 300)}
				buf   bytes.Buffer
			)

			for _, p := range []*packet{want, other, other, other} {
				if _, err := WriteTo(&buf, p); err != nil {
					t.Fatalf("could not write: %v", err)
				}
			}

			got := &packet{}
			if _, err := ReadFrom(&buf, got); err != nil {
				t.Fatalf("could not read: %v", err)
			}

			for buf.Len() > 0 {
				if _, err := ReadFrom(&buf, &packet{}); err != nil {
					t.Fatalf("could not read: %v", err)
				}
			}

			if !reflect.DeepEqual(got, want) {
				t.Errorf("packet was modified by reading the frames after it:\nwant %+v\ngot  %+v", want, got)
			}
		})

		for _, tc := range mockTests() {
			t.Run(tc.name, func(t *testing.T) {
				got := &MockData{order: tc.mock.order}
				if _, err := ReadFrom(bytes.NewReader(tc.frame), got); err != nil {
					t.Fatalf("could not read: %v", err)
				}

				// Frames of the same size as the one that was read, without a
				// byte in common with it, that are not decoded.
				for range 4 {
					frame := framed(fill(0xff, len(tc.wire)))
					if _, err := ReadFrom(bytes.NewReader(frame), rejecting{}); !errors.Is(err, errTestDecode) {
						t.Fatalf("unexpected error: want %v, got %v", errTestDecode, err)
					}
				}

				if !reflect.DeepEqual(got, tc.mock) {
					t.Errorf("mock data was modified by reading the frames after it:\nwant %+v\ngot  %+v", tc.mock, got)
				}
			})
		}
	})

	// The frame is read into a pooled buffer and decoded by a pooled decoder, so
	// the only allocations are those of the value that is decoded, of which the
	// counters have none.
	t.Run("does not allocate", func(t *testing.T) {
		if raceEnabled {
			t.Skip("a sync.Pool drops items at random when the race detector is enabled")
		}

		want := &counters{id: ulid.Make(), term: 7, index: 1 << 40, live: true}
		frame, err := Marshal(want)
		if err != nil {
			t.Fatalf("could not marshal: %v", err)
		}

		var (
			got    = &counters{}
			reader = bytes.NewReader(frame)
		)

		allocs := testing.AllocsPerRun(100, func() {
			reader.Reset(frame)
			if _, err := ReadFrom(reader, got); err != nil {
				t.Fatalf("could not read: %v", err)
			}
		})

		if allocs != 0 {
			t.Errorf("expected no allocations to read a value, got %v", allocs)
		}

		if *got != *want {
			t.Errorf("unexpected counters read: want %+v, got %+v", *want, *got)
		}
	})

	// A value that allocates when it is decoded is read with the allocations
	// that it is unmarshaled with: the decoders of both are pooled, so only the
	// value allocates.
	t.Run("allocates the same as unmarshal", func(t *testing.T) {
		if raceEnabled {
			t.Skip("a sync.Pool drops items at random when the race detector is enabled")
		}

		mock := benchMock(528, 21, 8)
		frame, err := Marshal(mock)
		if err != nil {
			t.Fatalf("could not marshal: %v", err)
		}

		unmarshal := testing.AllocsPerRun(100, func() {
			if err := Unmarshal(frame, &MockData{order: mock.order}); err != nil {
				t.Fatalf("could not unmarshal: %v", err)
			}
		})

		reader := bytes.NewReader(frame)
		read := testing.AllocsPerRun(100, func() {
			reader.Reset(frame)
			if _, err := ReadFrom(reader, &MockData{order: mock.order}); err != nil {
				t.Fatalf("could not read: %v", err)
			}
		})

		if read != unmarshal {
			t.Errorf("expected the %v allocations that unmarshal a value to read it, got %v", unmarshal, read)
		}
	})
}

// Random mock data structs, whose fields are encoded in a random order, must be
// read as the same struct from the frame that they are marshaled to.
func TestMarshalReadFrom(t *testing.T) {
	for range 256 {
		want := randomMockData()

		data, err := Marshal(want)
		if err != nil {
			t.Fatalf("could not marshal %+v: %v", want, err)
		}

		got := &MockData{order: want.order}
		n, err := ReadFrom(bytes.NewReader(data), got)
		if err != nil {
			t.Fatalf("could not read %+v from %x: %v", want, data, err)
		}

		if n != int64(len(data)) {
			t.Fatalf("expected the %d bytes marshaled to be read, got %d for %+v", len(data), n, want)
		}

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected mock data read from %x:\nwant %+v\ngot  %+v", data, want, got)
		}
	}
}

// Random mock data structs, whose fields are encoded in a random order, must be
// unmarshaled as the same struct from the frame that is written for them.
func TestWriteToUnmarshal(t *testing.T) {
	for range 256 {
		var (
			want = randomMockData()
			buf  bytes.Buffer
		)

		n, err := WriteTo(&buf, want)
		if err != nil {
			t.Fatalf("could not write %+v: %v", want, err)
		}

		if size := want.Size(); n != int64(wantUvarintLen(uint64(size))+size) || n != int64(buf.Len()) {
			t.Fatalf("expected %d bytes to be the frame of the Size() bytes written, got a size of %d and %d bytes for %+v", n, size, buf.Len(), want)
		}

		got := &MockData{order: want.order}
		if err = Unmarshal(buf.Bytes(), got); err != nil {
			t.Fatalf("could not unmarshal %+v from %x: %v", want, buf.Bytes(), err)
		}

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected mock data unmarshaled from %x:\nwant %+v\ngot  %+v", buf.Bytes(), want, got)
		}
	}
}

// Random mock data structs, whose fields are encoded in a random order, must be
// read as the same structs, in the order that they were written, from a stream
// that they are written to one after another.
func TestWriteToReadFrom(t *testing.T) {
	var (
		mocks  = make([]*MockData, 256)
		stream bytes.Buffer
		wrote  int64
	)

	for i := range mocks {
		mocks[i] = randomMockData()

		n, err := WriteTo(&stream, mocks[i])
		if err != nil {
			t.Fatalf("could not write %+v: %v", mocks[i], err)
		}
		wrote += n
	}

	if wrote != int64(stream.Len()) {
		t.Fatalf("expected the %d bytes of the stream to be written, got %d", stream.Len(), wrote)
	}

	readers := []struct {
		name string
		wrap func(io.Reader) io.Reader
	}{
		{"all at once", func(r io.Reader) io.Reader { return r }},
		{"one byte at a time", iotest.OneByteReader},
		{"half of each read", iotest.HalfReader},
		{"buffered", func(r io.Reader) io.Reader { return bufio.NewReaderSize(r, 512) }},
	}

	for _, reader := range readers {
		t.Run(reader.name, func(t *testing.T) {
			var (
				r    = reader.wrap(bytes.NewReader(stream.Bytes()))
				read int64
			)

			for i, want := range mocks {
				got := &MockData{order: want.order}
				n, err := ReadFrom(r, got)
				if err != nil {
					t.Fatalf("could not read mock data %d after %d bytes: %v", i, read, err)
				}
				read += n

				if !reflect.DeepEqual(got, want) {
					t.Fatalf("unexpected mock data %d read:\nwant %+v\ngot  %+v", i, want, got)
				}
			}

			if read != wrote {
				t.Errorf("expected the %d bytes written to be read, got %d", wrote, read)
			}

			if n, err := ReadFrom(r, &MockData{order: naturalOrder}); n != 0 || err != io.EOF {
				t.Errorf("expected io.EOF without any bytes read at the end of the stream, got %d bytes (%v)", n, err)
			}
		})
	}

	// The encoders and read buffers are pooled, so values that are written and
	// read at the same time must not share them.
	t.Run("concurrent", func(t *testing.T) {
		var wg sync.WaitGroup
		for worker := range 8 {
			wg.Go(func() {
				var buf bytes.Buffer
				for i := worker; i < len(mocks); i += 8 {
					want := mocks[i]
					if _, err := WriteTo(&buf, want); err != nil {
						t.Errorf("could not write mock data %d: %v", i, err)
						return
					}

					got := &MockData{order: want.order}
					if _, err := ReadFrom(&buf, got); err != nil {
						t.Errorf("could not read mock data %d: %v", i, err)
						return
					}

					if !reflect.DeepEqual(got, want) {
						t.Errorf("unexpected mock data %d read:\nwant %+v\ngot  %+v", i, want, got)
						return
					}
				}
			})
		}
		wg.Wait()
	})
}

//============================================================================
// Test Helper Functions
//============================================================================

// A uvarint holds 7 bits of the number in each byte, so a number needs another
// byte every time that it needs 7 more bits: k bytes hold numbers below 2^(7k).
func TestSizeUvarint(t *testing.T) {
	tests := []struct {
		x    uint64
		want int
	}{
		// Zero is one byte, not zero bytes.
		{0, 1},
		{1, 1},
		{2, 1},
		{100, 1},
		{127, 1},
		{128, 2},
		{255, 2},
		{256, 2},
		{300, 2},
		{16383, 2},
		{16384, 3},
		{math.MaxUint16, 3},
		{math.MaxUint32, 5},
		{math.MaxUint32 + 1, 5},
		{math.MaxInt64, 9},
		{math.MaxInt64 + 1, 10},
		{math.MaxUint64 - 1, 10},
		{math.MaxUint64, 10},
	}

	// The largest number of each length and the smallest number of the next;
	// those of one and two bytes are written out above.
	for k := 3; k <= 9; k++ {
		tests = append(tests,
			struct {
				x    uint64
				want int
			}{1<<(7*k) - 1, k},
			struct {
				x    uint64
				want int
			}{1 << (7 * k), k + 1},
		)
	}

	for _, tc := range tests {
		t.Run(fmt.Sprintf("%d", tc.x), func(t *testing.T) {
			if got := SizeUvarint(tc.x); got != tc.want {
				t.Errorf("unexpected length of uvarint %d: want %d, got %d", tc.x, tc.want, got)
			}
		})
	}
}

// A varint is zig-zag encoded, which uses one bit for the sign: k bytes hold the
// numbers from -2^(7k-1) up to but not including 2^(7k-1).
func TestSizeVarint(t *testing.T) {
	tests := []struct {
		x    int64
		want int
	}{
		// Zero and minus one are one byte, not zero bytes.
		{0, 1},
		{-1, 1},
		{1, 1},
		{-2, 1},
		{2, 1},
		{63, 1},
		{-64, 1},
		{64, 2},
		{-65, 2},
		{100, 2},
		{-100, 2},
		{127, 2},
		{-128, 2},
		{8191, 2},
		{-8192, 2},
		{8192, 3},
		{-8193, 3},
		{math.MaxInt32, 5},
		{math.MinInt32, 5},
		{math.MaxInt64 - 1, 10},
		{math.MaxInt64, 10},
		{math.MinInt64 + 1, 10},
		{math.MinInt64, 10},
	}

	// The largest and smallest numbers of each length and the numbers after
	// them, which are the smallest and largest of the next length; those of one
	// and two bytes are written out above.
	for k := 3; k <= 9; k++ {
		limit := int64(1) << (7*k - 1)
		tests = append(tests,
			struct {
				x    int64
				want int
			}{limit - 1, k},
			struct {
				x    int64
				want int
			}{limit, k + 1},
			struct {
				x    int64
				want int
			}{-limit, k},
			struct {
				x    int64
				want int
			}{-limit - 1, k + 1},
		)
	}

	for _, tc := range tests {
		t.Run(fmt.Sprintf("%d", tc.x), func(t *testing.T) {
			if got := SizeVarint(tc.x); got != tc.want {
				t.Errorf("unexpected length of varint %d: want %d, got %d", tc.x, tc.want, got)
			}
		})
	}
}

// The lengths must be the number of bytes that encoding/binary and the Encoder
// write, which is what an Encodable relies on to return an exact Size().
func TestSizeVarintMatchesEncoding(t *testing.T) {
	var (
		buf = make([]byte, binary.MaxVarintLen64)
		e   = &Encoder{}
	)

	checkUvarint := func(t *testing.T, x uint64) {
		t.Helper()
		want := binary.PutUvarint(buf, x)
		if got := SizeUvarint(x); got != want {
			t.Fatalf("unexpected length of uvarint %d (%#x): binary.PutUvarint wrote %d, got %d", x, x, want, got)
		}

		e.Reset()
		if n, _ := e.EncodeUint64(x); n != want {
			t.Fatalf("unexpected length of uvarint %d (%#x): binary.PutUvarint wrote %d, encoder wrote %d", x, x, want, n)
		}
	}

	checkVarint := func(t *testing.T, x int64) {
		t.Helper()
		want := binary.PutVarint(buf, x)
		if got := SizeVarint(x); got != want {
			t.Fatalf("unexpected length of varint %d (%#x): binary.PutVarint wrote %d, got %d", x, uint64(x), want, got)
		}

		e.Reset()
		if n, _ := e.EncodeInt64(x); n != want {
			t.Fatalf("unexpected length of varint %d (%#x): binary.PutVarint wrote %d, encoder wrote %d", x, uint64(x), want, n)
		}
	}

	t.Run("around powers of two", func(t *testing.T) {
		// Every number within 2 of every power of two, where lengths change.
		for shift := range 64 {
			for delta := int64(-2); delta <= 2; delta++ {
				x := uint64(1)<<shift + uint64(delta)
				checkUvarint(t, x)
				checkUvarint(t, ^x)
				checkVarint(t, int64(x))
				checkVarint(t, -int64(x))
				checkVarint(t, ^int64(x))
			}
		}
	})

	t.Run("small numbers", func(t *testing.T) {
		for x := int64(-70000); x <= 70000; x++ {
			checkVarint(t, x)
			checkUvarint(t, uint64(x+70000))
		}
	})

	t.Run("random numbers", func(t *testing.T) {
		// The numbers are random but the same in every run of the test; they
		// are shifted so that every length is as likely as any other.
		rng := rand.New(rand.NewPCG(0x6c616e69, 0x6c656e73))
		for range 100_000 {
			x := rng.Uint64() >> rng.UintN(64)
			checkUvarint(t, x)
			checkVarint(t, int64(x))
			checkVarint(t, -int64(x))
		}
	})
}

// A timestamp is the varint of its unix nanoseconds except for the zero time,
// which is a single byte even though its unix nanoseconds are not zero. The
// length must be the number of bytes that the Encoder writes, which is what an
// Encodable relies on to return an exact Size().
func TestSizeTime(t *testing.T) {
	var (
		ts   = time.Date(2026, 12, 3, 18, 7, 0, 123456789, time.UTC)
		east = time.FixedZone("east", 5*60*60)
	)

	tests := []struct {
		name string
		time time.Time
		want int
	}{
		{"zero time", time.Time{}, 1},
		{"zero time in another location", time.Time{}.In(east), 1},
		{"one nanosecond after epoch", time.Unix(0, 1), 1},
		{"one nanosecond before epoch", time.Unix(0, -1), 1},
		{"63 nanoseconds after epoch", time.Unix(0, 63), 1},
		{"64 nanoseconds after epoch", time.Unix(0, 64), 2},
		{"64 nanoseconds before epoch", time.Unix(0, -64), 1},
		{"65 nanoseconds before epoch", time.Unix(0, -65), 2},
		{"one second after epoch", time.Unix(1, 0), 5},
		{"before epoch", time.Date(1969, 7, 20, 20, 17, 40, 0, time.UTC), 8},
		{"timestamp", ts, 9},
		// The location is not encoded, only the instant in time.
		{"timestamp in another location", ts.In(east), 9},
		{"local time", time.Date(2026, 12, 3, 12, 7, 0, 1, time.Local), 9},
		{"latest time", time.Unix(0, math.MaxInt64), 10},
		{"earliest time", time.Unix(0, math.MinInt64), 10},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SizeTime(tc.time)
			if got != tc.want {
				t.Errorf("unexpected length of time %s: want %d, got %d", tc.time, tc.want, got)
			}

			e := &Encoder{}
			n, err := e.EncodeTime(tc.time)
			if err != nil {
				t.Fatalf("could not encode time: %v", err)
			}

			if n != got {
				t.Errorf("unexpected length of time %s: encoder wrote %d, got %d", tc.time, n, got)
			}
		})
	}

	// The monotonic clock reading of the current time is not encoded.
	t.Run("now", func(t *testing.T) {
		now := time.Now()

		e := &Encoder{}
		n, err := e.EncodeTime(now)
		if err != nil {
			t.Fatalf("could not encode time: %v", err)
		}

		if got := SizeTime(now); got != n {
			t.Errorf("unexpected length of time %s: encoder wrote %d, got %d", now, n, got)
		}
	})
}

// The sizes of slices of 16 byte identifiers, counted by hand: the uvarint of the
// number of identifiers, which needs a second byte from 128 of them and a third
// from 16384, and then 16 bytes for each identifier.
var identifierSliceSizes = []struct {
	count int
	want  int
}{
	// A slice without identifiers is the byte of its count, not zero bytes.
	{0, 1},
	{1, 17},
	{2, 33},
	{3, 49},
	{16, 257},
	{127, 2033},
	{128, 2050},
	{130, 2082},
	{16383, 262130},
	{16384, 262147},
}

// Checks the size of a nil slice and of a slice of each number of identifiers,
// whose size does not depend on what the identifiers are.
func runSizeSliceTests[T ~[16]byte](t *testing.T, size func([]T) int) {
	t.Helper()

	t.Run("nil", func(t *testing.T) {
		if got := size(nil); got != 1 {
			t.Errorf("unexpected size of a nil slice: want 1, got %d", got)
		}
	})

	for _, tc := range identifierSliceSizes {
		t.Run(fmt.Sprintf("count=%d", tc.count), func(t *testing.T) {
			ids := make([]T, tc.count)
			if got := size(ids); got != tc.want {
				t.Errorf("unexpected size of %d zero identifiers: want %d, got %d", tc.count, tc.want, got)
			}

			for i := range ids {
				ids[i] = T(fill(0xff, 16))
			}

			if got := size(ids); got != tc.want {
				t.Errorf("unexpected size of %d identifiers: want %d, got %d", tc.count, tc.want, got)
			}
		})
	}
}

func TestSizeUUIDSlice(t *testing.T) {
	runSizeSliceTests(t, SizeUUIDSlice)
}

func TestSizeULIDSlice(t *testing.T) {
	runSizeSliceTests(t, SizeULIDSlice)
}

func BenchmarkSizeVarint(b *testing.B) {
	b.Run("uvarint", func(b *testing.B) {
		var n int
		for i := 0; b.Loop(); i++ {
			n += SizeUvarint(uint64(i) << (i & 31))
		}
		_ = n
	})

	b.Run("varint", func(b *testing.B) {
		var n int
		for i := 0; b.Loop(); i++ {
			n += SizeVarint(-int64(i) << (i & 31))
		}
		_ = n
	})
}

func TestWriteReadFrame(t *testing.T) {
	large := make([]byte, 3*readChunk+17)
	_, err := crand.Read(large)
	if err != nil {
		t.Fatalf("could not generate a large payload: %v", err)
	}

	tests := []struct {
		name    string
		payload []byte
	}{
		{"Empty", []byte{}},
		{"Nil", nil},
		{"Byte", []byte{0x42}},
		{"Small", []byte("quack")},
		{"TwoByteSize", bytes.Repeat([]byte{0xab}, 200)},
		{"Large", large},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			n, err := WriteFrame(&buf, tc.payload)
			if err != nil {
				t.Fatalf("could not write the frame: %v", err)
			}

			if int(n) != FrameSize(len(tc.payload)) || buf.Len() != int(n) {
				t.Fatalf("expected %d bytes to be written, wrote %d (reported %d)", FrameSize(len(tc.payload)), buf.Len(), n)
			}

			// A frame written by WriteFrame is the same frame that Marshal writes for a
			// value that encodes the payload as fixed bytes.
			if expected, err := Marshal(raw(tc.payload)); err != nil || !bytes.Equal(expected, buf.Bytes()) {
				t.Fatalf("expected WriteFrame to write the same frame as Marshal (err=%v)", err)
			}

			// Two frames in a row are read back one at a time, then EOF.
			if _, err = WriteFrame(&buf, tc.payload); err != nil {
				t.Fatalf("could not write the second frame: %v", err)
			}

			for i := range 2 {
				payload, m, err := ReadFrame(&buf)
				if err != nil {
					t.Fatalf("could not read frame %d: %v", i, err)
				}
				if int(m) != FrameSize(len(tc.payload)) {
					t.Fatalf("expected frame %d to read %d bytes, read %d", i, FrameSize(len(tc.payload)), m)
				}
				if payload == nil || !bytes.Equal(payload, tc.payload) {
					t.Fatalf("expected frame %d to return a non-nil copy of the payload", i)
				}
			}

			if _, _, err = ReadFrame(&buf); err != io.EOF {
				t.Fatalf("expected io.EOF after the last frame, got %v", err)
			}
		})
	}

	t.Run("Truncated", func(t *testing.T) {
		var buf bytes.Buffer
		if _, err := WriteFrame(&buf, []byte("quack")); err != nil {
			t.Fatalf("could not write the frame: %v", err)
		}

		data := buf.Bytes()
		for i := 1; i < len(data); i++ {
			if _, _, err := ReadFrame(bytes.NewReader(data[:i])); err != io.ErrUnexpectedEOF {
				t.Fatalf("expected a frame truncated to %d bytes to return io.ErrUnexpectedEOF, got %v", i, err)
			}
		}
	})

	t.Run("ReturnsCopy", func(t *testing.T) {
		var buf bytes.Buffer
		for _, p := range []string{"first", "second"} {
			if _, err := WriteFrame(&buf, []byte(p)); err != nil {
				t.Fatalf("could not write the frame: %v", err)
			}
		}

		first, _, err := ReadFrame(&buf)
		if err != nil {
			t.Fatalf("could not read the first frame: %v", err)
		}
		if _, _, err = ReadFrame(&buf); err != nil {
			t.Fatalf("could not read the second frame: %v", err)
		}
		if string(first) != "first" {
			t.Fatalf("expected the first payload not to be overwritten by the next frame, got %q", first)
		}
	})

	t.Run("ShortWrite", func(t *testing.T) {
		for _, limit := range []int{0, 1, 3} {
			w := &shortWriter{limit: limit}
			if _, err := WriteFrame(w, []byte("quack")); err != io.ErrShortWrite {
				t.Fatalf("expected io.ErrShortWrite from a writer that accepts %d bytes, got %v", limit, err)
			}
		}
	})
}
