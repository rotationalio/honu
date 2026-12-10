package lani

import (
	"encoding/binary"
	"io"
	"math"
	"sync"
)

// A frame is how a value is marshaled, written and read: the size of the encoding
// of the value as a uvarint, followed by the encoding itself. This file holds the
// internals that encode and read frames for the functions in lani.go.

const (
	// Encoders and frame readers that have grown beyond these capacities are not
	// returned to their pools so that one large value does not pin its buffer.
	maxPooledEncoder = 64 << 10
	maxPooledReader  = 64 << 10

	// The most that a frame reader allocates on the word of the size of a frame,
	// before any of the frame has been received; after that its buffer is grown
	// to no more than twice the bytes that have been received.
	readChunk = 64 << 10
)

var (
	encoders     = sync.Pool{New: func() any { return &Encoder{} }}
	decoders     = sync.Pool{New: func() any { return &Decoder{} }}
	frameReaders = sync.Pool{New: func() any { return &frameReader{} }}
)

//============================================================================
// Encoding Frames
//============================================================================

// Returns an empty encoder from the pool. An encoder is returned to the pool with
// the bytes of a value whose encoding failed part of the way through, so it is
// reset here: those bytes must not be written with the next frame.
func getEncoder() *Encoder {
	e := encoders.Get().(*Encoder)
	e.Reset()
	return e
}

// Returns an encoder to the pool unless its buffer has grown too large to keep.
func putEncoder(e *Encoder) {
	if e.Cap() <= maxPooledEncoder {
		encoders.Put(e)
	}
}

// Encodes v as a frame after any data that is already in the encoder: the size of
// the encoding of v as a uvarint, followed by the encoding itself. ErrSizeMismatch
// is returned if v does not encode exactly Size() bytes; what has been encoded
// when an error is returned is not a frame and must be discarded.
func encodeFrame(e *Encoder, v Encodable) (err error) {
	// Nothing can be encoded in a negative number of bytes.
	size := v.Size()
	if size < 0 {
		return ErrSizeMismatch
	}

	start := e.Len()
	header := SizeUvarint(uint64(size))
	e.Grow(header + size)

	if _, err = e.EncodeUint64(uint64(size)); err != nil {
		return err
	}

	if _, err = v.Encode(e); err != nil {
		return err
	}

	// The size is written before the value is encoded, so the frame is corrupt
	// unless the value encoded exactly as many bytes as it said that it would.
	if e.Len()-start != header+size {
		return ErrSizeMismatch
	}
	return nil
}

//============================================================================
// Decoding Frames
//============================================================================

// Returns a decoder from the pool that decodes data from its first byte.
func getDecoder(data []byte) *Decoder {
	d := decoders.Get().(*Decoder)
	d.buf, d.i = data, 0
	return d
}

// Returns a decoder to the pool without the data that it decoded, so that the
// pool does not keep the data of the caller from being collected.
func putDecoder(d *Decoder) {
	d.buf, d.i = nil, 0
	decoders.Put(d)
}

//============================================================================
// Reading Frames
//============================================================================

// A frame reader holds the state that is reused between reads so that reading a
// frame does not allocate: the bytes of the size of the frame, the buffer that
// the frame is read into and the decoder that a value is decoded from it with.
type frameReader struct {
	header  [binary.MaxVarintLen64]byte
	buf     []byte
	decoder Decoder
}

// Returns a frame reader from the pool.
func getFrameReader() *frameReader {
	return frameReaders.Get().(*frameReader)
}

// Returns a frame reader to the pool unless its buffer has grown too large to
// keep. The frame that it has read is no longer valid: its buffer is overwritten
// by the next frame that is read.
func putFrameReader(f *frameReader) {
	// Do not keep a decoder in the pool that refers to the buffer of a frame.
	f.decoder = Decoder{}
	if cap(f.buf) <= maxPooledReader {
		frameReaders.Put(f)
	}
}

// Reads one frame from r into the buffer of the frame reader, which holds the
// encoding in the frame, without its size, when no error is returned and is empty
// when one is. Returns the number of bytes read from r, which are never more than
// the bytes of the frame.
//
// io.EOF is returned only if r is at EOF before the first byte of the frame and
// io.ErrUnexpectedEOF if it ends inside of the frame. ErrParseVarInt is returned
// if the size of the frame is not a uvarint of 64 bits and ErrTooLarge if it is
// more than the largest int, before any of the encoding is read.
//
// The size of the frame is not trusted: the buffer is only grown as the frame is
// received, so a frame that claims to be larger than the data that r holds is
// read into a buffer of no more than twice the bytes that are received, or one
// chunk if that is larger, rather than into a buffer of its size.
func (f *frameReader) read(r io.Reader) (n int64, err error) {
	// Discard the frame that was read before so that it is not mistaken for this
	// one if an error is returned.
	f.buf = f.buf[:0]

	// Read the size of the frame one byte at a time, stopping at the last byte of
	// the uvarint, which is the first one without its continuation bit set.
	var m, i int
	for {
		if i == len(f.header) {
			return n, ErrParseVarInt
		}

		m, err = io.ReadFull(r, f.header[i:i+1])
		n += int64(m)

		if err != nil {
			if err == io.EOF && i > 0 {
				err = io.ErrUnexpectedEOF
			}
			return n, err
		}

		if i++; f.header[i-1] < 0x80 {
			break
		}
	}

	size, k := binary.Uvarint(f.header[:i])
	if k <= 0 {
		return n, ErrParseVarInt
	}

	// A frame that is larger than the largest slice can never be decoded.
	if size > math.MaxInt {
		return n, ErrTooLarge
	}

	// Read the frame in chunks. The bytes that have been received are trusted to
	// be followed by as many bytes again (at least one chunk) but by no more than
	// the rest of the frame: the buffer is only grown to hold exactly that many.
	for total := int(size); len(f.buf) < total; {
		off := len(f.buf)
		if trusted := off + min(total-off, max(off, readChunk)); cap(f.buf) < trusted {
			f.buf = append(make([]byte, 0, trusted), f.buf...)
		}
		f.buf = f.buf[:min(total, cap(f.buf))]

		m, err = io.ReadFull(r, f.buf[off:])
		n += int64(m)

		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}

			// Part of a frame is not a frame.
			f.buf = f.buf[:0]
			return n, err
		}
	}

	return n, nil
}
