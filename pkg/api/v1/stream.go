package api

import "go.rtnl.ai/honu/pkg/lani"

//go:generate msgp

var (
	_ lani.Encodable = (*StreamStatus)(nil)
	_ lani.Decodable = (*StreamStatus)(nil)
)

// Frame kinds mark each frame of a lani stream (such as a list of objects or the
// versions of an object): each lani frame is preceded by its one byte kind, so that
// stored objects can be written as they are. Every stream, in lani or in
// newline-delimited JSON, ends with one status frame, so a stream without one was cut
// short.
const (
	FrameObject byte = 0x01 // an object, written as the stored object
	FrameStatus byte = 0x02 // the final status of the stream
)

//===========================================================================
// Stream Status
//===========================================================================

// StreamStatus is the final frame of every streamed list. Code is the HTTP status code
// of the stream as a whole: 200 if every object was sent, or the status of the error
// that ended the stream early, with the error in Message. Count is the number of
// objects that were sent before the status frame.
type StreamStatus struct {
	Code    int    `json:"code" msg:"code"`
	Message string `json:"message,omitempty" msg:"message,omitempty"`
	Count   uint64 `json:"count" msg:"count"`
}

// Size returns the number of bytes that Encode writes for the stream status.
func (s *StreamStatus) Size() int {
	return lani.SizeUvarint(uint64(uint32(s.Code))) + sizeString(s.Message) + lani.SizeUvarint(s.Count)
}

// Encode the stream status as its status code, message, and count. The status code is
// an HTTP status code, so it is encoded as an unsigned 32 bit integer.
func (s *StreamStatus) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeUint32(uint32(s.Code)); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(s.Message); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint64(s.Count); err != nil {
		return n + m, err
	}
	n += m
	return n, nil
}

// Decode the stream status in the order that Encode writes it.
func (s *StreamStatus) Decode(d *lani.Decoder) (err error) {
	var code uint32
	if code, err = d.DecodeUint32(); err != nil {
		return err
	}
	s.Code = int(code)

	if s.Message, err = d.DecodeString(); err != nil {
		return err
	}

	if s.Count, err = d.DecodeUint64(); err != nil {
		return err
	}
	return nil
}
