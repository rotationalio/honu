package lani

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"testing"
	"testing/iotest"
	"time"
)

//============================================================================
// Frame Test Helpers
//============================================================================

// Returns the frame of an encoding, which is what is marshaled and written for
// it: the length of the encoding as a uvarint followed by the encoding. The
// length is written by encoding/binary so that it is independent of the encoder.
func framed(encoding []byte) []byte {
	return append(binary.AppendUvarint(nil, uint64(len(encoding))), encoding...)
}

// meteredReader counts the bytes that are read from a reader and the calls to
// Read, and records the largest buffer that it was asked to read into.
type meteredReader struct {
	r        io.Reader
	read     int
	calls    int
	largest  int
	overread bool
}

func (r *meteredReader) Read(p []byte) (int, error) {
	// The caller has allocated at least len(p) bytes: that is in proportion to the
	// bytes that it has received if it is no more than twice the larger of one
	// chunk and the bytes that have been read.
	if len(p) > 2*max(readChunk, r.read) {
		r.overread = true
	}

	r.calls++
	r.largest = max(r.largest, len(p))

	n, err := r.r.Read(p)
	r.read += n
	return n, err
}

// The ways that a reader can return the bytes of a frame.
var testReaders = []struct {
	name string
	wrap func(io.Reader) io.Reader
}{
	{"all at once", func(r io.Reader) io.Reader { return r }},
	{"one byte at a time", iotest.OneByteReader},
	{"half of each read", iotest.HalfReader},
	{"last bytes with EOF", iotest.DataErrReader},
}

// The errors of the size of a frame, with the number of bytes that must have
// been read from the reader when they are returned: the size is read one byte at
// a time and nothing that follows it is read when it is not a size.
var frameSizeErrors = []struct {
	name string
	data []byte
	read int64
	want error
}{
	{"no data", nil, 0, io.EOF},
	{"unterminated size", []byte{0x80}, 1, io.ErrUnexpectedEOF},
	{"unterminated size of nine bytes", fill(0xff, 9), 9, io.ErrUnexpectedEOF},
	{"size over 64 bits", wire(fill(0xff, 9), []byte{0x02, 0x7f}), 10, ErrParseVarInt},
	{"size of eleven bytes", wire(fill(0x80, 10), []byte{0x01, 0x7f}), 10, ErrParseVarInt},
	{"size without data", []byte{0x01}, 1, io.ErrUnexpectedEOF},
	{"one byte longer than the data", []byte{0x02, 0x7f}, 2, io.ErrUnexpectedEOF},
	{"max int64 plus one", wire(fill(0x80, 9), []byte{0x01, 0x7f}), 10, ErrTooLarge},
	{"max uint64", wire(fill(0xff, 9), []byte{0x01, 0x7f}), 10, ErrTooLarge},
	{"max uint64 for no data", wire(fill(0xff, 9), []byte{0x01}), 10, ErrTooLarge},
}

//============================================================================
// Test Encoding Frames
//============================================================================

func TestEncodeFrame(t *testing.T) {
	// The frame is the size of the encoding and then the encoding. It is encoded
	// after the data that is already in the encoder, which Append relies on to
	// encode after the bytes of its destination.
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
			{"largest size of two bytes", raw(seq(16383)), wire([]byte{0xff, 0x7f}, seq(16383))},
			{"smallest size of three bytes", raw(seq(16384)), wire([]byte{0x80, 0x80, 0x01}, seq(16384))},
		}

		for _, tc := range mockTests() {
			tests = append(tests, test{"mock data/" + tc.name, tc.mock, tc.frame})
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				for _, state := range encoderStates {
					t.Run(state.name, func(t *testing.T) {
						e, unread := state.setup()
						if err := encodeFrame(e, tc.v); err != nil {
							t.Fatalf("could not encode frame: %v", err)
						}

						checkInvariants(t, e)

						want := wire(unread, tc.want)
						if got := e.Bytes(); !bytes.Equal(got, want) {
							t.Errorf("unexpected frame encoded:\nwant %x\ngot  %x", want, got)
						}
					})
				}
			})
		}
	})

	// Frames are encoded one after another into the same encoder.
	t.Run("sequence", func(t *testing.T) {
		var (
			e    = &Encoder{}
			want []byte
		)

		for _, tc := range mockTests() {
			if err := encodeFrame(e, tc.mock); err != nil {
				t.Fatalf("could not encode frame of %s: %v", tc.name, err)
			}
			want = append(want, tc.frame...)
		}

		if got := e.Bytes(); !bytes.Equal(got, want) {
			t.Errorf("unexpected frames encoded:\nwant %x\ngot  %x", want, got)
		}
	})

	// Size() is written to the frame before the value is encoded, so the frame
	// would not be the size that it says it is if Encode wrote any other number
	// of bytes. The bytes that are encoded for the frame are counted from the
	// data that was already in the encoder, whose length must not make up for a
	// size that is wrong.
	t.Run("size mismatch", func(t *testing.T) {
		tc := newMockTest("", shuffledOrder, fullMock, zeroMock)

		for _, state := range encoderStates {
			_, unread := state.setup()

			sizes := []int{
				0, 1, smallBufferSize, len(tc.wire) - 1, len(tc.wire) + 1, 2 * len(tc.wire), 1 << 16,
				len(tc.frame), len(tc.wire) - len(unread) - 1, len(tc.wire) + len(unread) + 1,
				-1, -10, -11, -len(tc.wire), math.MinInt,
			}

			for _, size := range sizes {
				t.Run(fmt.Sprintf("%s/size=%d", state.name, size), func(t *testing.T) {
					var (
						e, _ = state.setup()
						err  error
					)

					if r := catch(func() { err = encodeFrame(e, sized{Encodable: tc.mock, size: size}) }); r != nil {
						t.Fatalf("unexpected panic: %v", r)
					}

					if !errors.Is(err, ErrSizeMismatch) {
						t.Errorf("unexpected error: want %v, got %v", ErrSizeMismatch, err)
					}

					checkInvariants(t, e)
				})
			}

			t.Run(state.name+"/exact size", func(t *testing.T) {
				e, unread := state.setup()
				if err := encodeFrame(e, sized{Encodable: tc.mock, size: len(tc.wire)}); err != nil {
					t.Fatalf("could not encode frame: %v", err)
				}

				want := wire(unread, tc.frame)
				if got := e.Bytes(); !bytes.Equal(got, want) {
					t.Errorf("unexpected frame encoded:\nwant %x\ngot  %x", want, got)
				}
			})
		}
	})

	// The error of the value is returned as it is, not as a size mismatch for
	// the bytes that it did not encode.
	t.Run("encode error", func(t *testing.T) {
		tests := []struct {
			name string
			v    Encodable
			want error
		}{
			{"first field", &MockData{F13: time.Unix(0, 0), order: []int{13}}, ErrUnrepresentableTime},
			{"after bytes are encoded", failing{}, errTestEncode},
		}

		for _, tc := range tests {
			for _, state := range encoderStates {
				t.Run(tc.name+"/"+state.name, func(t *testing.T) {
					e, _ := state.setup()
					if err := encodeFrame(e, tc.v); !errors.Is(err, tc.want) || errors.Is(err, ErrSizeMismatch) {
						t.Errorf("unexpected error: want %v, got %v", tc.want, err)
					}

					checkInvariants(t, e)
				})
			}
		}
	})

	// An encoder from the pool is empty even though encoders are returned to the
	// pool with the bytes of a frame that could not be encoded.
	t.Run("pooled encoder", func(t *testing.T) {
		for range 16 {
			e := getEncoder()
			if e.Len() != 0 || e.off != 0 {
				t.Fatalf("expected an empty encoder from the pool, got %d bytes at offset %d", e.Len(), e.off)
			}

			if err := encodeFrame(e, failing{}); !errors.Is(err, errTestEncode) {
				t.Fatalf("unexpected error: want %v, got %v", errTestEncode, err)
			}

			if e.Len() == 0 {
				t.Fatal("expected the bytes encoded before the error to be left in the encoder")
			}
			putEncoder(e)
		}
	})

	// An encoder that has grown past the limit is dropped rather than pooled, so
	// that one large value does not keep its buffer allocated: it is never the
	// encoder that is taken from the pool next.
	t.Run("large encoder is not pooled", func(t *testing.T) {
		for range 16 {
			e := &Encoder{}
			e.Grow(maxPooledEncoder + 1)
			putEncoder(e)

			if got := getEncoder(); got == e {
				t.Fatalf("expected an encoder with a buffer of %d bytes to be dropped", e.Cap())
			}
		}
	})
}

//============================================================================
// Test Decoding Frames
//============================================================================

func TestPooledDecoder(t *testing.T) {
	// A decoder from the pool decodes the data that it is taken for from its first
	// byte, wherever the decoder was when it was returned to the pool, and does
	// not refer to that data once it is returned.
	t.Run("reused", func(t *testing.T) {
		for i := range 16 {
			data := []byte{byte(i), 0x2a, 0x07}

			d := getDecoder(data)
			if len(d.buf) != len(data) || &d.buf[0] != &data[0] || d.i != 0 {
				t.Fatalf("expected a decoder at the start of the data, got %d bytes at index %d", len(d.buf), d.i)
			}

			// The decoder is returned part of the way through the data.
			for _, want := range data[:2] {
				if got, err := d.DecodeByte(); err != nil || got != want {
					t.Fatalf("unexpected byte decoded: want %#x, got %#x (%v)", want, got, err)
				}
			}

			putDecoder(d)
			if d.buf != nil || d.i != 0 {
				t.Fatalf("expected the decoder to be cleared, got %d bytes at index %d", len(d.buf), d.i)
			}
		}
	})

	// Decoders that are in use at the same time are not the same decoder, as they
	// are when a value unmarshals another value while it is decoded.
	t.Run("in use", func(t *testing.T) {
		outer, inner := getDecoder([]byte{0x01}), getDecoder([]byte{0x02})
		defer putDecoder(outer)
		defer putDecoder(inner)

		if outer == inner {
			t.Fatal("expected two decoders, got the same decoder twice")
		}

		if got, err := outer.DecodeByte(); err != nil || got != 0x01 {
			t.Errorf("unexpected byte decoded by the first decoder: want 0x01, got %#x (%v)", got, err)
		}

		if got, err := inner.DecodeByte(); err != nil || got != 0x02 {
			t.Errorf("unexpected byte decoded by the second decoder: want 0x02, got %#x (%v)", got, err)
		}
	})
}

//============================================================================
// Test Reading Frames
//============================================================================

func TestFrameReader(t *testing.T) {
	// A frame that is no larger than a chunk is read in one read after the reads
	// of each byte of its size; larger frames are read whatever their size is in
	// relation to the chunks that they are read in. The buffer of the frame
	// reader is the encoding in the frame, without its size.
	t.Run("frame sizes", func(t *testing.T) {
		sizes := []int{
			0, 1, 2, 127, 128, 129, 16383, 16384,
			readChunk - 1, readChunk, readChunk + 1,
			2*readChunk - 1, 2 * readChunk, 2*readChunk + 1,
			4 * readChunk, 5*readChunk + 3, 1<<20 + 1,
		}

		for _, size := range sizes {
			var (
				want  = seq(size)
				frame = framed(want)
			)

			for _, reader := range testReaders {
				t.Run(fmt.Sprintf("size=%d/%s", size, reader.name), func(t *testing.T) {
					f := &frameReader{}
					n, err := f.read(reader.wrap(bytes.NewReader(frame)))
					if err != nil {
						t.Fatalf("could not read: %v", err)
					}

					if n != int64(len(frame)) {
						t.Errorf("unexpected number of bytes read: want %d, got %d", len(frame), n)
					}

					if !bytes.Equal(f.buf, want) {
						t.Errorf("unexpected data read: want %d bytes, got %d bytes that differ", len(want), len(f.buf))
					}
				})
			}

			// The reads of a frame that is followed by more data.
			t.Run(fmt.Sprintf("size=%d/reads", size), func(t *testing.T) {
				var (
					trailer = []byte{0xee, 0xef}
					src     = bytes.NewReader(wire(frame, trailer))
					reader  = &meteredReader{r: src}
					f       = &frameReader{}
				)

				if _, err := f.read(reader); err != nil {
					t.Fatalf("could not read: %v", err)
				}

				if !bytes.Equal(f.buf, want) {
					t.Errorf("unexpected data read: want %d bytes, got %d bytes that differ", len(want), len(f.buf))
				}

				if src.Len() != len(trailer) {
					t.Errorf("expected the %d bytes after the frame to be left unread, got %d", len(trailer), src.Len())
				}

				if reader.overread {
					t.Errorf("expected reads in proportion to the bytes received, got a read of %d bytes", reader.largest)
				}

				if size <= readChunk {
					calls := len(frame) - size
					if size > 0 {
						calls++
					}

					if reader.calls != calls {
						t.Errorf("expected the frame to be read in %d reads, got %d", calls, reader.calls)
					}
					return
				}

				// The buffer of a larger frame is doubled rather than grown by a
				// chunk at a time, so that the bytes that have been received are
				// copied a number of times that is logarithmic in its size.
				if limit := len(frame) - size + 1 + bits.Len(uint(size/readChunk)); reader.calls > limit {
					t.Errorf("expected the frame to be read in at most %d reads, got %d", limit, reader.calls)
				}
			})
		}
	})

	// The frame that was read before is not left in the buffer when the size of
	// the next frame is an error.
	t.Run("size error", func(t *testing.T) {
		for _, tc := range frameSizeErrors {
			for _, reader := range testReaders[:3] {
				t.Run(tc.name+"/"+reader.name, func(t *testing.T) {
					f := &frameReader{}
					if _, err := f.read(bytes.NewReader(framed(seq(32)))); err != nil {
						t.Fatalf("could not read: %v", err)
					}

					n, err := f.read(reader.wrap(bytes.NewReader(tc.data)))
					if !errors.Is(err, tc.want) {
						t.Errorf("unexpected error: want %v, got %v", tc.want, err)
					}

					if n != tc.read {
						t.Errorf("unexpected number of bytes read: want %d, got %d", tc.read, n)
					}

					if len(f.buf) != 0 {
						t.Errorf("expected an empty buffer with an error, got %d bytes", len(f.buf))
					}
				})
			}
		}
	})

	// The size of a frame is not trusted: a frame that claims to be larger than
	// the data that follows it is read into a buffer that is in proportion to
	// the bytes that are received, and not into a buffer of the size it claims.
	t.Run("untrusted size", func(t *testing.T) {
		claims := []uint64{readChunk + 1, 1 << 20, 1 << 30, math.MaxInt32}
		if bits.UintSize == 64 {
			claims = append(claims, 1<<40, math.MaxInt64)
		}

		for _, claim := range claims {
			for _, received := range []int{0, 1, 100, readChunk - 1, readChunk, readChunk + 1, 3*readChunk + 7, 1 << 20} {
				if uint64(received) >= claim {
					continue
				}

				t.Run(fmt.Sprintf("claim=%d/received=%d", claim, received), func(t *testing.T) {
					data := append(binary.AppendUvarint(nil, claim), seq(received)...)
					reader := &meteredReader{r: bytes.NewReader(data)}

					f := &frameReader{}
					n, err := f.read(reader)
					if err != io.ErrUnexpectedEOF {
						t.Errorf("unexpected error: want %v, got %v", io.ErrUnexpectedEOF, err)
					}

					if n != int64(len(data)) {
						t.Errorf("unexpected number of bytes read: want %d, got %d", len(data), n)
					}

					if reader.overread {
						t.Errorf("expected reads in proportion to the %d bytes received, got a read of %d bytes", received, reader.largest)
					}

					// The buffer is at most doubled by the bytes that are received.
					if limit := max(readChunk, 2*received); cap(f.buf) > limit {
						t.Errorf("expected a buffer of at most %d bytes for the %d bytes received, got %d", limit, received, cap(f.buf))
					}

					if len(f.buf) != 0 {
						t.Errorf("expected an empty buffer with an error, got %d bytes", len(f.buf))
					}
				})
			}
		}
	})

	// Every prefix of a frame is missing data: the reader ends before the frame
	// does, which is only io.EOF when it ends before the frame begins.
	t.Run("truncated", func(t *testing.T) {
		for _, size := range []int{0, 1, 127, 128, 300} {
			frame := framed(seq(size))

			for _, reader := range testReaders {
				t.Run(fmt.Sprintf("size=%d/%s", size, reader.name), func(t *testing.T) {
					for n := range len(frame) {
						want := io.ErrUnexpectedEOF
						if n == 0 {
							want = io.EOF
						}

						f := &frameReader{}
						read, err := f.read(reader.wrap(bytes.NewReader(frame[:n:n])))
						if err != want {
							t.Errorf("expected %v for the first %d of %d bytes, got %v", want, n, len(frame), err)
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
		frame := framed(seq(300))
		header := len(frame) - 300

		for _, after := range []int{0, 1, header, header + 1, len(frame) / 2, len(frame) - 1} {
			t.Run(fmt.Sprintf("after=%d", after), func(t *testing.T) {
				f := &frameReader{}
				reader := io.MultiReader(bytes.NewReader(frame[:after]), iotest.ErrReader(errTestRead))

				n, err := f.read(reader)
				if !errors.Is(err, errTestRead) {
					t.Errorf("unexpected error: want %v, got %v", errTestRead, err)
				}

				if n != int64(after) {
					t.Errorf("unexpected number of bytes read: want %d, got %d", after, n)
				}
			})
		}
	})

	// A frame reader reads one frame after another into the same buffer, which
	// holds only the frame that was read last and is not allocated again for a
	// frame that it has the capacity for.
	t.Run("reuse", func(t *testing.T) {
		var (
			f      = &frameReader{}
			stream bytes.Buffer
			sizes  = []int{300, 0, 5, 300, 70000, 12, 70000, 1}
		)

		for _, size := range sizes {
			stream.Write(framed(fill(byte(size), size)))
		}

		for _, size := range sizes {
			if _, err := f.read(&stream); err != nil {
				t.Fatalf("could not read a frame of %d bytes: %v", size, err)
			}

			if want := fill(byte(size), size); !bytes.Equal(f.buf, want) {
				t.Fatalf("unexpected data read for a frame of %d bytes: got %d bytes that differ", size, len(f.buf))
			}
		}

		if n, err := f.read(&stream); n != 0 || err != io.EOF {
			t.Errorf("expected io.EOF without any bytes read after the last frame, got %d bytes (%v)", n, err)
		}

		var (
			frame    = framed(seq(4096))
			reader   = bytes.NewReader(frame)
			capacity = cap(f.buf)
		)

		allocs := testing.AllocsPerRun(100, func() {
			reader.Reset(frame)
			if _, err := f.read(reader); err != nil {
				t.Fatalf("could not read: %v", err)
			}
		})

		if allocs != 0 || cap(f.buf) != capacity {
			t.Errorf("expected no allocations to read a frame into a buffer of %d bytes, got %v and a buffer of %d bytes", capacity, allocs, cap(f.buf))
		}
	})

	// A frame reader that is returned to the pool does not refer to the buffer
	// of its frame through its decoder.
	t.Run("pooled frame reader", func(t *testing.T) {
		f := getFrameReader()
		if _, err := f.read(bytes.NewReader(framed(seq(32)))); err != nil {
			t.Fatalf("could not read: %v", err)
		}

		f.decoder = Decoder{buf: f.buf, i: 7}
		putFrameReader(f)

		if f.decoder.buf != nil || f.decoder.i != 0 {
			t.Errorf("expected the decoder to be cleared, got %d bytes at index %d", len(f.decoder.buf), f.decoder.i)
		}
	})

	// A frame reader whose buffer has grown past the limit is dropped rather
	// than pooled, so that one large frame does not keep its buffer allocated.
	t.Run("large frame reader is not pooled", func(t *testing.T) {
		for range 16 {
			f := &frameReader{buf: make([]byte, 0, maxPooledReader+1)}
			putFrameReader(f)

			if got := getFrameReader(); got == f {
				t.Fatalf("expected a frame reader with a buffer of %d bytes to be dropped", cap(f.buf))
			}
		}
	})
}
