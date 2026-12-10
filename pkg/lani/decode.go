package lani

import (
	"encoding/binary"
	"io"
	"math"
	"time"
	"uuid"

	"go.rtnl.ai/ulid"
)

// Decoder is similar to a bytes.Reader, allowing a sequential decoding of byte frames,
// so that every repeated decoding advances the internal index to the next frame.
type Decoder struct {
	buf []byte
	i   int
}

// Create a new decoder to decode the given byte array.
func NewDecoder(data []byte) *Decoder {
	return &Decoder{buf: data, i: 0}
}

//===========================================================================
// Decoder Read Methods
//===========================================================================

// Decode a frame from the underlying byte slice by first reading the length of
// bytes from the frame then returning a byte array of that length. Returns an
// error if the underlying data does not contain a frame representation.
func (d *Decoder) Decode() (out []byte, err error) {
	var rl int
	if rl, err = d.readLength(); err != nil {
		return nil, err
	}

	// If there is no following data return a nil slice.
	if rl == 0 {
		return nil, nil
	}

	// Find the stop index: readLength ensures that it is within the data.
	j := d.i + rl

	// Read the data
	out = make([]byte, rl)
	copy(out, d.buf[d.i:j])

	// Advance the read index
	d.i += rl
	return out, nil
}

// Decode a string frame from the underlying byte slice as a frame (see Decode).
func (d *Decoder) DecodeString() (_ string, err error) {
	var rl int
	if rl, err = d.readLength(); err != nil {
		return "", err
	}

	// Convert the bytes of the frame directly so that they are only copied once;
	// readLength ensures that the frame is within the data.
	out := string(d.buf[d.i : d.i+rl])

	// Advance the read index
	d.i += rl
	return out, nil
}

// Decode a string slice from the underlying buffer where the string slice is a
// multi-frame structure. The first element is the number of elements in the
// array, and then each array after that is a string frame.
func (d *Decoder) DecodeStringSlice() (out []string, err error) {
	// Find the number of elements in the string slice.
	var nstrs int
	if nstrs, err = d.readLength(); err != nil {
		return nil, err
	}

	// If the array is empty return nil
	if nstrs == 0 {
		return nil, nil
	}

	// Begin decoding the string slice
	out = make([]string, nstrs)
	for i := 0; i < nstrs; i++ {
		if out[i], err = d.DecodeString(); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// Decode a single byte from the buffer
func (d *Decoder) DecodeByte() (byte, error) {
	if d.i >= len(d.buf) {
		return 0x0, io.EOF
	}

	c := d.buf[d.i]
	d.i += 1
	return c, nil
}

// Decode a bool from the next byte in the buffer
func (d *Decoder) DecodeBool() (_ bool, err error) {
	var c byte
	if c, err = d.DecodeByte(); err != nil {
		return false, err
	}

	switch c {
	case 0x0:
		return false, nil
	case 0x1:
		return true, nil
	default:
		return false, ErrParseBoolean
	}
}

// Decode a uint8 from the next byte in the buffer
func (d *Decoder) DecodeUint8() (uint8, error) {
	return d.DecodeByte()
}

// Decode a uint32 from the underlying buffer; a value that does not fit into 32
// bits is an error and is not truncated.
func (d *Decoder) DecodeUint32() (uint32, error) {
	if d.i >= len(d.buf) {
		return 0, io.EOF
	}

	// Find the stop index without going over the length of the buffer
	j := d.i + binary.MaxVarintLen32
	if j > len(d.buf) {
		j = len(d.buf)
	}

	// Decode the Uvarint; its five bytes can hold up to 35 bits.
	v, k := binary.Uvarint(d.buf[d.i:j])
	if k <= 0 || v > math.MaxUint32 {
		return 0, ErrParseVarInt
	}

	d.i += k
	return uint32(v), nil
}

// Decode a uint64 from the underlying buffer
func (d *Decoder) DecodeUint64() (uint64, error) {
	if d.i >= len(d.buf) {
		return 0, io.EOF
	}

	// Find the stop index without going over the length of the buffer
	j := d.i + binary.MaxVarintLen64
	if j > len(d.buf) {
		j = len(d.buf)
	}

	// Decode the Uvarint
	v, k := binary.Uvarint(d.buf[d.i:j])
	if k <= 0 {
		return 0, ErrParseVarInt
	}

	d.i += k
	return v, nil
}

// Decode an int64 from the underlying buffer
func (d *Decoder) DecodeInt64() (int64, error) {
	if d.i >= len(d.buf) {
		return 0, io.EOF
	}

	// Find the stop index without going over the length of the buffer
	j := d.i + binary.MaxVarintLen64
	if j > len(d.buf) {
		j = len(d.buf)
	}

	// Decode the Uvarint
	v, k := binary.Varint(d.buf[d.i:j])
	if k <= 0 {
		return 0, ErrParseVarInt
	}

	d.i += k
	return v, nil
}

// Decode n fixed bytes from the buffer without using a frame. Returns
// ErrNegativeLength if n is negative and nil without an error if n is zero, even
// when all of the data has been decoded, because no bytes are encoded for it.
//
// The slice that is returned is a copy of the bytes, as the slice returned by
// Decode is: it does not alias the data that the decoder was created with, so it
// can be retained and modified after that data is overwritten. ReadFrom relies on
// this to decode from a read buffer that it reuses for the next frame.
func (d *Decoder) DecodeFixed(n int) ([]byte, error) {
	if n < 0 {
		return nil, ErrNegativeLength
	}

	if n == 0 {
		return nil, nil
	}

	if d.i >= len(d.buf) {
		return nil, io.EOF
	}

	// Compare n to the bytes that remain: adding it to the index can overflow.
	if n > len(d.buf)-d.i {
		return nil, io.ErrUnexpectedEOF
	}

	// Copy the bytes; n has been checked against the data so it is safe to allocate.
	out := make([]byte, n)
	copy(out, d.buf[d.i:])

	// Advance the read index
	d.i += n
	return out, nil
}

// Decode fixed bytes from the buffer into dst without using a frame and without
// allocating: exactly len(dst) bytes are decoded, so a struct decodes an array
// field in place with DecodeFixedTo(s.field[:]). As with DecodeFixed, nothing is
// decoded and no error is returned if dst is empty, even when all of the data has
// been decoded, because no bytes are encoded for it.
//
// If an error is returned then nothing has been decoded and dst is not modified:
// io.EOF if all of the data has been decoded and io.ErrUnexpectedEOF if fewer
// bytes than len(dst) remain.
func (d *Decoder) DecodeFixedTo(dst []byte) error {
	if len(dst) == 0 {
		return nil
	}

	if d.i >= len(d.buf) {
		return io.EOF
	}

	if len(dst) > len(d.buf)-d.i {
		return io.ErrUnexpectedEOF
	}

	// Copy the bytes and advance the read index
	d.i += copy(dst, d.buf[d.i:])
	return nil
}

// Decode a ULID as 16 fixed bytes from the underlying buffer.
func (d *Decoder) DecodeULID() (ulid.ULID, error) {
	if d.i >= len(d.buf) {
		return ulid.ULID{}, io.EOF
	}

	if d.i+16 > len(d.buf) {
		return ulid.ULID{}, io.ErrUnexpectedEOF
	}

	out := ulid.ULID(d.buf[d.i : d.i+16])
	d.i += 16
	return out, nil
}

// Decode a UUID as 16 fixed bytes from the underlying buffer.
func (d *Decoder) DecodeUUID() (uuid.UUID, error) {
	if d.i >= len(d.buf) {
		return uuid.UUID{}, io.EOF
	}

	if d.i+16 > len(d.buf) {
		return uuid.UUID{}, io.ErrUnexpectedEOF
	}

	out := uuid.UUID(d.buf[d.i : d.i+16])
	d.i += 16
	return out, nil
}

// Decode a timestamp from the underlying buffer.
func (d *Decoder) DecodeTime() (_ time.Time, err error) {
	var ts int64
	if ts, err = d.DecodeInt64(); err != nil {
		return time.Time{}, err
	}

	// Handle zero-valued time
	if ts == 0 {
		return time.Time{}, nil
	}

	t := time.Unix(0, ts).In(time.UTC)
	return t, nil
}

// Decode a struct (must implement the Decodable interface). This function performs
// a nil check and returns if the underlying data is nil or not; otherwise it decodes
// the struct into s.
func (d *Decoder) DecodeStruct(s Decodable) (isNil bool, err error) {
	var notNil bool
	if notNil, err = d.DecodeBool(); err != nil {
		return false, err
	}

	if notNil {
		if err = s.Decode(d); err != nil {
			return !notNil, err
		}
	}

	return !notNil, nil
}

//===========================================================================
// Internal Decoder Methods
//===========================================================================

func (d *Decoder) readLength() (int, error) {
	// Check to make sure we haven't reached the read limit.
	if d.i >= len(d.buf) {
		return 0, io.EOF
	}

	// Find the stop index without going over the length of the buffer
	j := d.i + binary.MaxVarintLen64
	if j > len(d.buf) {
		j = len(d.buf)
	}

	// get the read length and the index that we read to.
	rl, k := binary.Uvarint(d.buf[d.i:j])
	if k <= 0 {
		return -1, ErrNoLength
	}

	// The length cannot be more than the bytes that remain after it: a frame is
	// that many bytes, a string slice is at least one byte per string and a PID
	// slice is 16 bytes per PID. Checking
	// it here stops a malformed length from overflowing an int or sizing an
	// allocation; the length is not read when it is longer than the data.
	if rl > uint64(len(d.buf)-d.i-k) {
		return -1, io.ErrUnexpectedEOF
	}

	// Advance the read index and return the read length
	d.i += k
	return int(rl), nil
}
