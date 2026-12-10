package lani

import (
	"bytes"
	"encoding/gob"
	"io"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"
)

// The mock data structs that lani is compared to gob with, which are the same
// in every run of the benchmarks. MockData is given to gob as it is: gob encodes
// its exported fields, which are all of them but the order, and does not defer
// to its Encode and Decode methods because they are not the methods of a
// GobEncoder or an encoding.BinaryMarshaler.
var benchMocks = []struct {
	name string
	mock func() *MockData
}{
	// The zero value of every field.
	{"zero", func() *MockData { return &MockData{order: naturalOrder} }},

	// A value in every field but the nested struct, with a few bytes of data.
	{"small", func() *MockData { return newMockTest("", naturalOrder, fullMock).mock }},

	// The average of the structs returned by randomMockData: 528 bytes of data
	// and 21 strings of 8 characters, with a nested struct of the same size.
	{"typical", func() *MockData { return benchMock(528, 21, 8) }},

	// The largest of the structs returned by randomMockData.
	{"large", func() *MockData { return benchMock(1024, 42, 12) }},
}

// Returns a mock data struct with a nested struct of the same size, which have
// random values, as the structs returned by randomMockData do, that are the same
// in every run: both have the given number of bytes of data and strings of the
// given length.
func benchMock(data, strs, strlen int) *MockData {
	rng := rand.New(rand.NewPCG(0x6c616e69, 0x676f62))
	random := func(p []byte) {
		for i := range p {
			p[i] = byte(rng.UintN(256))
		}
	}

	leaf := func() *MockData {
		m := &MockData{
			F1:    make([]byte, data),
			F3:    make([]string, strs),
			F4:    byte(rng.UintN(256)),
			F5:    true,
			F6:    uint8(rng.UintN(256)),
			F7:    rng.Uint32(),
			F8:    rng.Uint64(),
			F9:    int64(rng.Uint64()),
			F13:   time.Date(2026, 12, 3, 18, 7, 0, 123456789, time.UTC),
			order: naturalOrder,
		}

		random(m.F1)
		random(m.F10[:])
		random(m.F11[:])
		random(m.F12[:])

		// Printable characters, as the strings of randomMockData are.
		str := func() string {
			s := make([]byte, strlen)
			for i := range s {
				s[i] = byte(' ' + rng.IntN('~'-' '+1))
			}
			return string(s)
		}

		m.F2 = str()
		for i := range m.F3 {
			m.F3[i] = str()
		}
		return m
	}

	m := leaf()
	m.F14 = leaf()
	return m
}

// requireMockEqual stops the benchmark if a codec did not round trip the mock
// data, so that a broken decode path cannot produce a result. The order is not
// one of the fields that gob encodes, so it is not compared.
func requireMockEqual(b *testing.B, want, got *MockData) {
	b.Helper()
	for m := got; m != nil; m = m.F14 {
		m.order = want.order
	}

	if !reflect.DeepEqual(got, want) {
		b.Fatalf("mock data did not round trip:\nwant %+v\ngot  %+v", want, got)
	}
}

// repeatReader is an endless stream of the same message, used to feed a
// long-lived gob decoder without holding b.N encoded structs in memory.
type repeatReader struct {
	data []byte
	off  int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	n := copy(p, r.data[r.off:])
	r.off = (r.off + n) % len(r.data)
	return n, nil
}

// BenchmarkMockDataMarshal compares the lani encoding of MockData to gob. The
// codecs pair up by how the output buffer is managed:
//
//   - lani and gob produce a new []byte for every struct; gob needs a new
//     encoder to do so, which writes the type definition with every struct.
//   - lani-reuse and gob-stream write into a reused buffer; lani-reuse appends
//     the same frame that lani marshals to a reused []byte with Append, and
//     gob-stream uses one long-lived encoder, so the type definition is only
//     written once and is excluded from the measurement.
func BenchmarkMockDataMarshal(b *testing.B) {
	for _, bm := range benchMocks {
		mock := bm.mock()

		b.Run("mock="+bm.name, func(b *testing.B) {
			b.Run("codec=lani", func(b *testing.B) {
				var (
					out []byte
					err error
				)

				b.ReportAllocs()
				for b.Loop() {
					if out, err = Marshal(mock); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(len(out)), "wire-bytes")
			})

			b.Run("codec=gob", func(b *testing.B) {
				var n int

				b.ReportAllocs()
				for b.Loop() {
					var buf bytes.Buffer
					if err := gob.NewEncoder(&buf).Encode(mock); err != nil {
						b.Fatal(err)
					}
					n = buf.Len()
				}
				b.ReportMetric(float64(n), "wire-bytes")
			})

			b.Run("codec=lani-reuse", func(b *testing.B) {
				// The first value grows the buffer to the size of the frame.
				buf, err := Append(nil, mock)
				if err != nil {
					b.Fatal(err)
				}

				b.ReportAllocs()
				for b.Loop() {
					if buf, err = Append(buf[:0], mock); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(len(buf)), "wire-bytes")
			})

			b.Run("codec=gob-stream", func(b *testing.B) {
				var buf bytes.Buffer
				enc := gob.NewEncoder(&buf)

				// The first value on a stream carries the type definition.
				if err := enc.Encode(mock); err != nil {
					b.Fatal(err)
				}

				b.ReportAllocs()
				for b.Loop() {
					buf.Reset()
					if err := enc.Encode(mock); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(buf.Len()), "wire-bytes")
			})
		})
	}
}

// BenchmarkMockDataUnmarshal compares the lani decoding of MockData to gob.
// Every codec decodes into a new struct, so each one allocates its data, its
// strings and its nested struct.
//
//   - lani decodes one encoded struct held in memory.
//   - gob decodes one self-contained message with a new decoder, which has to
//     read and compile the type definition for every struct.
//   - gob-stream decodes from one long-lived decoder, so the type definition is
//     only read once and is excluded from the measurement.
func BenchmarkMockDataUnmarshal(b *testing.B) {
	for _, bm := range benchMocks {
		mock := bm.mock()

		b.Run("mock="+bm.name, func(b *testing.B) {
			b.Run("codec=lani", func(b *testing.B) {
				data, err := Marshal(mock)
				if err != nil {
					b.Fatal(err)
				}

				check := &MockData{order: mock.order}
				if err := Unmarshal(data, check); err != nil {
					b.Fatal(err)
				}
				requireMockEqual(b, mock, check)

				b.ReportAllocs()
				for b.Loop() {
					got := &MockData{order: mock.order}
					if err := Unmarshal(data, got); err != nil {
						b.Fatal(err)
					}
				}
			})

			b.Run("codec=gob", func(b *testing.B) {
				var buf bytes.Buffer
				if err := gob.NewEncoder(&buf).Encode(mock); err != nil {
					b.Fatal(err)
				}
				data := buf.Bytes()

				check := &MockData{}
				if err := gob.NewDecoder(bytes.NewReader(data)).Decode(check); err != nil {
					b.Fatal(err)
				}
				requireMockEqual(b, mock, check)

				b.ReportAllocs()
				for b.Loop() {
					got := &MockData{}
					if err := gob.NewDecoder(bytes.NewReader(data)).Decode(got); err != nil {
						b.Fatal(err)
					}
				}
			})

			b.Run("codec=gob-stream", func(b *testing.B) {
				var buf bytes.Buffer
				enc := gob.NewEncoder(&buf)

				// The first value on a stream carries the type definition.
				if err := enc.Encode(mock); err != nil {
					b.Fatal(err)
				}
				first := bytes.Clone(buf.Bytes())

				// Every value after the first is encoded without it.
				buf.Reset()
				if err := enc.Encode(mock); err != nil {
					b.Fatal(err)
				}
				value := bytes.Clone(buf.Bytes())

				dec := gob.NewDecoder(io.MultiReader(bytes.NewReader(first), &repeatReader{data: value}))

				// Decode the first value to consume the type definition, and a
				// repeated value to check the steady state that is measured.
				for range 2 {
					check := &MockData{}
					if err := dec.Decode(check); err != nil {
						b.Fatal(err)
					}
					requireMockEqual(b, mock, check)
				}

				b.ReportAllocs()
				for b.Loop() {
					got := &MockData{}
					if err := dec.Decode(got); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
