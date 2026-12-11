/*
Lani is sky or heavens in Hawaiian and also sounds like line; we've chosen this word to
represent Honu's byte serialization format for data storage; encoding in a serial or
single skyward direction and decoding in a landward direction.
*/
package lani

import (
	"encoding/binary"
	"io"
	"math/bits"
	"time"
	"uuid"

	"go.rtnl.ai/ulid"
)

// Specifies the interface for objects that can be encoded using lani.
type Encodable interface {
	// Must return the exact number of bytes that will be written by Encode. For varints
	// use the SizeUvarint and SizeVarint functions to get the size of the encoded value.
	Size() int

	// The object itself will decide how to encode itself into the encoder, generally by
	// specifying the order with which to call the Encoder's methods. The encoder
	// handles the various data types and encoding logic.
	Encode(*Encoder) (int, error)
}

// Specifies the interface for objects that can be decoded using lani.
type Decodable interface {
	// The object itself will decide how to decode itself from the decoder, generally by
	// specify the decode order in the same exact order as the Encode method. The
	// decoder must not be used after Decode returns: Unmarshal and ReadFrom reuse it
	// for the next value that is decoded.
	Decode(*Decoder) error
}

// Marshal an encodable type into a new byte slice for storage or serialization.
// The data is a frame: the size of the encoding of v as a uvarint, followed by the
// encoding itself. The size isn't necessary for the marshal/unmarshal path, but
// makes Marshal compatible with ReadFrom: Marshal returns the bytes that WriteTo
// writes. ErrSizeMismatch is returned if v does not encode exactly Size() bytes.
// Use Append to marshal into a buffer that is reused.
func Marshal(v Encodable) (out []byte, err error) {
	return Append(nil, v)
}

// Append marshals an encodable type to the end of dst and returns the extended
// slice, as the append built-in does: the frame is written into the capacity of
// dst if it has room for it, otherwise dst is copied to a larger buffer. The bytes
// that are appended are the bytes that Marshal returns, so a buffer is reused by
// appending to buf[:0] and values are marshaled one after another by appending to
// the slice that was returned for the value before.
//
// If an error is returned then the slice that is returned is nil. The bytes of dst
// are never modified, but the capacity that follows them may have been written to.
func Append(dst []byte, v Encodable) (_ []byte, err error) {
	// The encoder is pooled so that it is not allocated for every value, but it
	// encodes into dst rather than into its own buffer, which it gets back to
	// keep for the next value that is written with it.
	encoder := getEncoder()
	buf := encoder.buf
	encoder.buf = dst

	err = encodeFrame(encoder, v)
	dst = encoder.buf

	encoder.buf = buf
	putEncoder(encoder)

	if err != nil {
		return nil, err
	}
	return dst, nil
}

// Unmarshal a decodable type from a byte slice for deserialization. The data must
// be exactly one frame as created by Marshal, Append or WriteTo, whose bytes are
// exactly the encoding of v: io.ErrUnexpectedEOF is returned if the data is shorter
// than the size of the frame and ErrTrailingData is returned if any bytes follow
// the frame or remain in the frame after v has been decoded.
func Unmarshal(data []byte, v Decodable) (err error) {
	// The decoder is passed to v, so it would be allocated on the heap for every
	// value that is unmarshaled if it was not pooled.
	decoder := getDecoder(data)
	defer putDecoder(decoder)

	// Read the encoded size of the frame from the beginning of the byte slice.
	// This ensures that Unmarshal can read from a byte slice created by WriteTo.
	var size uint64
	if size, err = decoder.DecodeUint64(); err != nil {
		return err
	}

	// The size must be exactly the number of bytes that follow it. The lengths are
	// compared as unsigned integers because the size is untrusted and converting
	// it to an int could overflow or truncate it to the length of the data.
	switch remaining := uint64(len(data) - decoder.i); {
	case size > remaining:
		return io.ErrUnexpectedEOF
	case size < remaining:
		return ErrTrailingData
	}

	if err = v.Decode(decoder); err != nil {
		return err
	}

	// This check is still necessary: the size check above ensures that the data is
	// exactly one frame, but only this check ensures that v decoded all of the
	// bytes in the frame, e.g. when the frame is the encoding of a different type.
	if decoder.i < len(decoder.buf) {
		return ErrTrailingData
	}
	return nil
}

// WriteTo writes v to w as a frame, the same bytes that are returned by Marshal,
// in a single call to Write and returns the number of bytes written. If v cannot
// be encoded, nothing is written and an error is returned. io.ErrShortWrite is
// returned if w writes fewer bytes than the frame without returning an error.
func WriteTo(w io.Writer, v Encodable) (_ int64, err error) {
	encoder := getEncoder()
	defer putEncoder(encoder)

	if err = encodeFrame(encoder, v); err != nil {
		return 0, err
	}

	buf := encoder.Bytes()
	n, err := w.Write(buf)
	if err == nil && n < len(buf) {
		err = io.ErrShortWrite
	}
	return int64(n), err
}

// ReadFrom reads one frame from r, as written by WriteTo or returned by Marshal,
// and decodes it into v, returning the number of bytes read from r. No bytes are
// read after the end of the frame, so frames can be read one after another from
// the same reader. To make this possible the size of the frame is read one byte
// at a time: use a buffered reader if reads from r are expensive.
//
// io.EOF is returned only if r is at EOF before the first byte of the frame, so
// it reports that there are no more frames; io.ErrUnexpectedEOF is returned if r
// ends inside of the frame. ErrParseVarInt is returned if the size of the frame
// cannot be parsed and ErrTooLarge if it is larger than a frame can be.
//
// If v cannot be decoded from the frame then the error of v is returned, except
// that io.EOF, which means that v needs more bytes than the frame holds, is
// returned as io.ErrUnexpectedEOF. ErrTrailingData is returned if bytes remain in
// the frame after v is decoded. In both cases all of the frame has been read, so
// the next frame can still be read from r.
//
// The size of the frame is not trusted: the read buffer is only grown as the
// frame is received, so a frame that claims to be larger than the data that r
// holds is read into a buffer of no more than twice the bytes that are received,
// or one chunk (64KiB) if that is larger, rather than into a buffer of its size.
func ReadFrom(r io.Reader, v Decodable) (n int64, err error) {
	frame := getFrameReader()
	defer putFrameReader(frame)

	if n, err = frame.read(r); err != nil {
		return n, err
	}

	// The decoder does not return slices that alias the buffer of the frame, so
	// the buffer can be reused for the next frame as soon as v is decoded.
	frame.decoder = Decoder{buf: frame.buf}
	if err = v.Decode(&frame.decoder); err != nil {
		// The end of the frame is not the end of the reader.
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return n, err
	}

	if frame.decoder.i < len(frame.buf) {
		return n, ErrTrailingData
	}
	return n, nil
}

// WriteFrame writes payload to w as a frame: the size of the payload as a uvarint,
// followed by the payload, which is written as it is rather than copied into an
// encoder, so that bytes that are already encoded (such as a stored object) can be
// sent without decoding or copying them. The size and the payload are written in
// separate calls to Write. Returns the number of bytes written; io.ErrShortWrite is
// returned if w writes fewer bytes than it is given without returning an error.
func WriteFrame(w io.Writer, payload []byte) (n int64, err error) {
	var header [binary.MaxVarintLen64]byte
	size := binary.PutUvarint(header[:], uint64(len(payload)))

	var m int
	m, err = w.Write(header[:size])
	n += int64(m)
	if err == nil && m < size {
		err = io.ErrShortWrite
	}

	if err != nil || len(payload) == 0 {
		return n, err
	}

	m, err = w.Write(payload)
	n += int64(m)
	if err == nil && m < len(payload) {
		err = io.ErrShortWrite
	}
	return n, err
}

// ReadFrame reads one frame from r and returns its payload without decoding it. The
// payload is a copy that the caller owns; an empty frame returns an empty, non-nil
// payload. The errors and the handling of an untrusted frame size are the same as for
// ReadFrom: io.EOF is returned only if r is at EOF before the frame.
func ReadFrame(r io.Reader) (payload []byte, n int64, err error) {
	frame := getFrameReader()
	defer putFrameReader(frame)

	if n, err = frame.read(r); err != nil {
		return nil, n, err
	}
	return append([]byte{}, frame.buf...), n, nil
}

// FrameSize returns the number of bytes that WriteFrame writes for a payload of n bytes.
func FrameSize(n int) int {
	return SizeUvarint(uint64(n)) + n
}

//============================================================================
// Helper Functions
//============================================================================

// SizeUvarint returns the number of bytes that binary.PutUvarint writes for x.
func SizeUvarint(x uint64) int {
	return (bits.Len64(x|1) + 6) / 7
}

// SizeVarint returns the number of bytes that binary.PutVarint writes for x, which
// is the length of the uvarint of the zig-zag encoding of x.
func SizeVarint(x int64) int {
	return SizeUvarint(uint64(x<<1 ^ x>>63))
}

// SizeTime returns the number of bytes that Encoder.EncodeTime writes for t: one
// byte for the zero time and otherwise the length of the varint of its unix
// nanoseconds. Nothing is written for a time that EncodeTime rejects with
// ErrUnrepresentableTime, for which the length returned is from 1 to 10 bytes.
func SizeTime(t time.Time) int {
	if t.IsZero() {
		return 1
	}
	return SizeVarint(t.UnixNano())
}

// Size of uuid.UUID and ulid.ULID
const uuSize = 16

func SizeUUIDSlice(uuids []uuid.UUID) int {
	return SizeUvarint(uint64(len(uuids))) + uuSize*len(uuids)
}

func SizeULIDSlice(ulids []ulid.ULID) int {
	return SizeUvarint(uint64(len(ulids))) + uuSize*len(ulids)
}
