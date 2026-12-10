package lani

import (
	"encoding/binary"
	"math"
	"reflect"
	"time"
	"uuid"

	"go.rtnl.ai/ulid"
)

const (
	maxInt          = int(^uint(0) >> 1)
	smallBufferSize = 64
)

// The earliest and latest times that can be represented as int64 unix nanoseconds.
var (
	minTime = time.Unix(0, math.MinInt64)
	maxTime = time.Unix(0, math.MaxInt64)
)

// Encoder is similar to a bytes.Buffer in that it maintains an internal buffer that
// it keeps at the largest capacity its seen for repeated encodings. To use the
// Encoder, sequentially encode values or objects to the buffer then read the encoded
// data using the Bytes() method.
//
// The encoder reuses its buffer: the slice returned by Bytes() is only valid until
// the next call to an Encode method, Grow, or Reset. Copy the slice if the data is
// needed after the encoder is written to again.
type Encoder struct {
	buf []byte
	off int
}

func NewEncoder(buf []byte) *Encoder {
	return &Encoder{buf: buf, off: 0}
}

//===========================================================================
// Get Encoded Data
//===========================================================================

// Bytes returns the data encoded so far and advances the offset so that the same
// buffer can be reused for additional encoding in the future.
//
// The slice that is returned aliases the encoder's buffer and is valid only until
// the next call to an Encode method, Grow, or Reset, any of which may overwrite it
// (as with bytes.Buffer). The slice also shares the spare capacity of the buffer,
// so appending to it may overwrite data that is encoded afterwards. Copy the slice,
// e.g. with bytes.Clone, to retain or modify the data.
func (e *Encoder) Bytes() []byte {
	if e.empty() {
		// If empty, reset to recover space
		e.Reset()
		return nil
	}

	// Return the byte slice currently available and increment the offset as
	// the last encoded object has been read off of the encoder.
	out := e.buf[e.off:]
	e.off += len(out)
	return out
}

//===========================================================================
// Encoder Write Methods
//===========================================================================

// Grow the encoder's write capacity, if necessary, to guarantee space for
// another n bytes. Grow should be called with an Encodable.Size() to ensure
// the entire encodable can be written without additional allocations.
func (e *Encoder) Grow(n int) {
	if n < 0 {
		panic(ErrGrowNegative)
	}
	m := e.grow(n)
	e.buf = e.buf[:m]
}

// Encode a frame to the underlying byte slice consisting of the length of the
// byte array and the specified byte array to be written.
func (e *Encoder) Encode(p []byte) (int, error) {
	// Ensure we have capacity to write exactly the frame (length + bytes)
	size := SizeUvarint(uint64(len(p))) + len(p)
	m, ok := e.tryGrowByReslice(size)
	if !ok {
		m = e.grow(size)
	}

	// Write the length portion of the frame
	i := binary.PutUvarint(e.buf[m:], uint64(len(p)))

	// Copy in the data
	n := copy(e.buf[m+i:], p)
	return n + i, nil
}

// Encode a string frame with length to the underlying byte slice (see Encode).
// Shortcut for Encode([]byte(s))
func (e *Encoder) EncodeString(s string) (int, error) {
	return e.Encode([]byte(s))
}

// Encode a string slice as a multi-frame where the first component is the length
// of the slice and the following components are individual string frames.
func (e *Encoder) EncodeStringSlice(strs []string) (b int, err error) {
	// Compute the exact size needed to encode the string array
	size := SizeUvarint(uint64(len(strs)))
	for _, s := range strs {
		size += SizeUvarint(uint64(len(s))) + len(s)
	}

	m, ok := e.tryGrowByReslice(size)
	if !ok {
		m = e.grow(size)
	}

	// Write the number of elements in the array
	i := binary.PutUvarint(e.buf[m:], uint64(len(strs)))
	b += i

	// Reset the write index and the buffer to include the array length
	m += i

	// Encode the strings in the string slice
	for _, s := range strs {
		// Encode the string frame length
		j := binary.PutUvarint(e.buf[m:], uint64(len(s)))

		// Copy in the string
		n := copy(e.buf[m+j:], s)
		m += n + j
		b += n + j
	}

	e.buf = e.buf[:m]
	return
}

// Encode a single byte by writing only that byte to the underlying buffer without
// an array. We expect the decoder to understand it is only reading a single byte.
func (e *Encoder) EncodeByte(c byte) (int, error) {
	m, ok := e.tryGrowByReslice(1)
	if !ok {
		m = e.grow(1)
	}
	e.buf[m] = c
	return 1, nil
}

// Encode a bool as a single byte (1 for true, 0 for false).
func (e *Encoder) EncodeBool(b bool) (int, error) {
	if b {
		return e.EncodeByte(0x1)
	}
	return e.EncodeByte(0x0)
}

// Encode a uint8 to the underlying buffer without a frame.
// Primarily used for short enums and bools.
// Shortcut for EncodeByte(byte(c))
func (e *Encoder) EncodeUint8(c uint8) (int, error) {
	return e.EncodeByte(byte(c))
}

// Encode a Uint32 to the underlying buffer.
func (e *Encoder) EncodeUint32(n uint32) (int, error) {
	// Ensure we have capacity to write exactly the bytes of the varint
	// NOTE: widening incurs no performance cost, but writing a Uint32 as a Uint64
	// would require an additional allocation and copy.
	size := SizeUvarint(uint64(n))
	m, ok := e.tryGrowByReslice(size)
	if !ok {
		m = e.grow(size)
	}
	return binary.PutUvarint(e.buf[m:], uint64(n)), nil
}

// Encode a Uint64 to the underlying buffer.
func (e *Encoder) EncodeUint64(n uint64) (int, error) {
	// Ensure we have capacity to write exactly the bytes of the varint
	size := SizeUvarint(n)
	m, ok := e.tryGrowByReslice(size)
	if !ok {
		m = e.grow(size)
	}
	return binary.PutUvarint(e.buf[m:], n), nil
}

// Encode an Int64 to the underlying buffer.
func (e *Encoder) EncodeInt64(n int64) (int, error) {
	// Ensure we have capacity to write exactly the bytes of the varint
	size := SizeVarint(n)
	m, ok := e.tryGrowByReslice(size)
	if !ok {
		m = e.grow(size)
	}
	return binary.PutVarint(e.buf[m:], n), nil
}

// Encode a fixed number of bytes without a frame to the underlying buffer. We
// expect the decoder to understand exactly how many bytes it needs to read.
func (e *Encoder) EncodeFixed(p []byte) (int, error) {
	m, ok := e.tryGrowByReslice(len(p))
	if !ok {
		m = e.grow(len(p))
	}
	return copy(e.buf[m:], p), nil
}

// Encode a ULID which is always 16 bytes to the frame.
// Shortcut for EncodeFixed(u[:])
func (e *Encoder) EncodeULID(u ulid.ULID) (int, error) {
	return e.EncodeFixed(u[:])
}

// Encode a UUID which is always 16 bytes to the frame.
// Shortcut for EncodeFixed(u[:])
func (e *Encoder) EncodeUUID(u uuid.UUID) (int, error) {
	return e.EncodeFixed(u[:])
}

// Encode a timestamp as a unix epoch int64 with nanoseconds resolution; the zero
// time is encoded as 0.
//
// Returns ErrUnrepresentableTime without writing anything if the timestamp would
// not be decoded as the same instant in time: when it is outside of the range of
// int64 unix nanoseconds (before 1677-09-21 or after 2262-04-11) or when it is the
// unix epoch itself, because 0 is reserved for the zero time.
func (e *Encoder) EncodeTime(t time.Time) (int, error) {
	if t.IsZero() {
		return e.EncodeInt64(0)
	}

	if t.Before(minTime) || t.After(maxTime) {
		return 0, ErrUnrepresentableTime
	}

	ns := t.UnixNano()
	if ns == 0 {
		return 0, ErrUnrepresentableTime
	}
	return e.EncodeInt64(ns)
}

// Encode a struct (must implement the Encodable interface) as a bool indicating
// if the struct is nil or not with the raw data of the struct following.
func (e *Encoder) EncodeStruct(s Encodable) (n int, err error) {
	var m int
	isNil := isNilEncodable(s)
	if m, err = e.EncodeBool(!isNil); err != nil {
		return n + m, err
	}
	n += m

	if !isNil {
		if m, err = s.Encode(e); err != nil {
			return n + m, err
		}
		n += m
	}

	return
}

func isNilEncodable(s Encodable) bool {
	iv := reflect.ValueOf(s)
	if !iv.IsValid() {
		return true
	}

	switch iv.Kind() {
	case reflect.Ptr, reflect.Slice, reflect.Map, reflect.Func, reflect.Interface:
		return iv.IsNil()
	default:
		return false
	}
}

//===========================================================================
// Encoder Information Methods
//===========================================================================

// Len returns the number of bytes of the unread portion of the encoder.
func (e *Encoder) Len() int {
	return len(e.buf) - e.off
}

// Cap returns the capacity of the encoder's underlying byte slice.
func (e *Encoder) Cap() int {
	return cap(e.buf)
}

// Resets the buffer to be empty, but retains the underlying storage.
func (e *Encoder) Reset() {
	e.buf = e.buf[:0]
	e.off = 0
}

// empty reports whether the unread portion of the encoder is empty.
func (e *Encoder) empty() bool { return len(e.buf) <= e.off }

//===========================================================================
// Growing the Encoder Buffer
//===========================================================================

// Grow the buffer to guarantee space for n more bytes.
// If the buffer can't grow it will panic with ErrTooLarge.
func (e *Encoder) grow(n int) int {
	m := e.Len()

	// If empty, reset to recover space
	if m == 0 && e.off != 0 {
		e.Reset()
	}

	// Try to grow by means of a reslice.
	if i, ok := e.tryGrowByReslice(n); ok {
		return i
	}

	// Allocate new underlying storage with a minimum buffer size.
	if e.buf == nil && n <= smallBufferSize {
		e.buf = make([]byte, n, smallBufferSize)
		return 0
	}

	// Find the space or allocate new space if necessary
	c := cap(e.buf)
	if n <= c/2-m {
		// Slide data down instead of allocating a new slice. This is reached when
		// more than half of the buffer has been read by Bytes() and both the unread
		// data and the n new bytes fit into half of the capacity.
		copy(e.buf, e.buf[e.off:])
	} else if c > maxInt-c-n {
		// If we can't grow the slice then we need to panic
		panic(ErrTooLarge)
	} else {
		// Allocate space for the n bytes we need, at least doubling the capacity
		e.buf = growSlice(e.buf[e.off:], e.off+n)
	}

	// Restore offset and length
	e.off = 0
	e.buf = e.buf[:m+n]
	return m
}

// An inlineable version of grow for the fast-case where the internal
// buffer only needs to be resliced.
func (e *Encoder) tryGrowByReslice(n int) (int, bool) {
	if l := len(e.buf); n <= cap(e.buf)-l {
		e.buf = e.buf[:l+n]
		return l, true
	}
	return 0, false
}

// growSlice grows b by n, preserving the original content of b. The capacity is at
// least doubled so that repeated writes are amortized, as the buffer in the standard
// library does; a buffer with no capacity is allocated with exactly n bytes so that
// Grow(Size()) on a new encoder does not allocate more than is needed.
func growSlice(b []byte, n int) []byte {
	defer func() {
		if recover() != nil {
			panic(ErrTooLarge)
		}
	}()

	c := len(b) + n
	if c < 2*cap(b) {
		c = 2 * cap(b)
	}

	buf := append([]byte(nil), make([]byte, c)...)
	copy(buf, b)
	return buf[:len(b)]
}
