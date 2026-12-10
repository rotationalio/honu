package lani

import "errors"

var (
	ErrGrowNegative = errors.New("cannot grow encoder by negative value")

	// ErrTooLarge reports that more space is needed than can be allocated, both to
	// encode and to read a frame. An Encoder panics with it when its buffer cannot
	// be grown to hold more encoded data, as a bytes.Buffer does, and so do Marshal,
	// Append and WriteTo, which encode with one. ReadFrom returns it as an error
	// for a frame whose size is larger than the largest slice that could hold it.
	ErrTooLarge = errors.New("encoding or frame is too large to allocate space for")

	ErrNoLength            = errors.New("field not written with length value")
	ErrNegativeLength      = errors.New("cannot decode a negative number of bytes")
	ErrParseBoolean        = errors.New("could not parse boolean value")
	ErrParseVarInt         = errors.New("could not parse varint")
	ErrSizeMismatch        = errors.New("encoded bytes do not match the size of the value")
	ErrTrailingData        = errors.New("data remains after the value was decoded")
	ErrUnrepresentableTime = errors.New("time cannot be represented as unix nanoseconds")
)
