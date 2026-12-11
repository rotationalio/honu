package client

import (
	"bufio"
	"fmt"
	"io"
	"iter"
	"net/http"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store/object"
)

// Stream is a streamed reply, such as a list of objects or the versions of an object,
// which the server sends as a sequence of lani frames: each frame is preceded by its
// one byte kind, and the stream ends with a status frame (see api.StreamStatus).
//
// Read the objects with Objects, which closes the stream when it ends, when the caller
// stops early, or when the context of the request is cancelled; closing the stream
// before its end resets it, so that the server stops writing it and releases its read
// transaction. Close the stream if Objects is not called.
type Stream struct {
	rep    *http.Response
	reader *bufio.Reader
	status *api.StreamStatus
	closed bool
}

// Stream sends a request for a streamed reply and returns the stream once the server
// has started it. The request accepts lani, the format of every stream the client
// reads. A reply whose status is not 2xx is returned as an *api.StatusError, and a
// reply that is not lani as ErrUnexpectedContentType.
func (s *APIv1) Stream(req *http.Request) (_ *Stream, err error) {
	req.Header.Set("Accept", mime.HONU.String())

	var rep *http.Response
	if rep, err = s.client.Do(req); err != nil {
		return nil, fmt.Errorf("could not execute request: %w", err)
	}

	if rep.StatusCode < 200 || rep.StatusCode >= 300 {
		defer rep.Body.Close()
		return nil, decodeError(rep)
	}

	if format, perr := mime.Parse(rep.Header.Get("Content-Type")); perr != nil || format != mime.HONU {
		rep.Body.Close()
		return nil, fmt.Errorf("%w: %q", ErrUnexpectedContentType, rep.Header.Get("Content-Type"))
	}

	// lani.ReadFrame reads the frame size one byte at a time, so buffer the body.
	return &Stream{rep: rep, reader: bufio.NewReader(rep.Body)}, nil
}

// Objects returns an iterator over the objects in the stream, each a copy of the
// stored object (its metadata and its document) that the caller may keep. The stream
// is closed when the iterator ends or the caller stops early.
//
// The iterator ends with an error, yielded with a nil object, if the stream does not
// end with a status frame (ErrTruncatedStream), if it has a frame of an unknown kind
// (ErrUnknownFrame), or if the server ended it early, in which case the error is an
// *api.StatusError with the status of the stream. Status returns the status frame of a
// stream that has ended.
func (s *Stream) Objects() iter.Seq2[object.Object, error] {
	return func(yield func(object.Object, error) bool) {
		defer s.Close()

		for {
			obj, err := s.next()
			if err != nil {
				yield(nil, err)
				return
			}

			// The status frame ends the stream.
			if obj == nil {
				if serr := s.statusError(); serr != nil {
					yield(nil, serr)
				}
				return
			}

			if !yield(obj, nil) {
				return
			}
		}
	}
}

// Status returns the status frame of the stream, or nil if the stream has not been read
// to its end.
func (s *Stream) Status() *api.StreamStatus {
	return s.status
}

// Close closes the stream. Closing a stream that has not been read to its end resets
// it, so that the server stops writing it.
func (s *Stream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.rep.Body.Close()
}

// Reads the next frame of the stream and returns the object it holds, or nil if it is
// the status frame, which is kept in the stream.
func (s *Stream) next() (_ object.Object, err error) {
	if s.closed {
		return nil, ErrStreamClosed
	}

	var kind byte
	if kind, err = s.reader.ReadByte(); err != nil {
		return nil, streamError(err)
	}

	switch kind {
	case api.FrameObject:
		var payload []byte
		if payload, _, err = lani.ReadFrame(s.reader); err != nil {
			return nil, streamError(err)
		}
		return object.Object(payload), nil

	case api.FrameStatus:
		status := &api.StreamStatus{}
		if _, err = lani.ReadFrom(s.reader, status); err != nil {
			return nil, streamError(err)
		}
		s.status = status

		// Nothing may follow the status frame.
		if _, err = s.reader.ReadByte(); !errors.Is(err, io.EOF) {
			return nil, ErrTrailingFrames
		}
		return nil, nil

	default:
		return nil, fmt.Errorf("%w: 0x%02x", ErrUnknownFrame, kind)
	}
}

// Returns the error of a stream that the server ended early, or nil if every object
// was sent.
func (s *Stream) statusError() error {
	if s.status.Code >= 200 && s.status.Code < 300 {
		return nil
	}
	return &api.StatusError{Code: s.status.Code, Reply: api.Reply{Success: false, Error: s.status.Message}}
}

// Returns the error of a stream that could not be read: a stream that ends before its
// status frame, at a frame boundary or within a frame, is truncated, and any other
// error (such as a cancelled context or a reset stream) is returned as it is.
func streamError(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrTruncatedStream
	}
	return err
}
