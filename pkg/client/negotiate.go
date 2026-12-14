package client

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/mime"
)

// The client sends and receives each value in its format (lani by default, see
// WithFormat) if the value can be encoded or decoded in that format, and in JSON
// otherwise, which every value supports. Since the server negotiates every request
// from its Content-Type and Accept headers, the client can use a binary format for the
// values that support it, such as collections and indexes in lani or msgpack, and JSON
// for the rest, such as object metadata when the format is msgpack.

// Returns the format to send v in: the client's format if v can be encoded in it,
// otherwise JSON.
func (s *APIv1) encodeFormat(v any) mime.MIME {
	switch s.format {
	case mime.HONU:
		if _, ok := v.(lani.Encodable); ok {
			return mime.HONU
		}
	case mime.MSGPACK:
		if _, ok := v.(msgp.Encodable); ok {
			return mime.MSGPACK
		}
	}
	return mime.JSON
}

// Returns the format to accept a reply decoded into v in: the client's format if v can
// be decoded from it, otherwise JSON. A request without a reply (v is nil) accepts the
// client's format, so that an error reply, which every format supports, is sent in it.
func (s *APIv1) decodeFormat(v any) mime.MIME {
	if v == nil {
		return s.format
	}

	switch s.format {
	case mime.HONU:
		switch v.(type) {
		case lani.Decodable, frameDecoder:
			return mime.HONU
		}
	case mime.MSGPACK:
		switch v := v.(type) {
		case frameDecoder:
			if v.msgpackable() {
				return mime.MSGPACK
			}
		case msgp.Decodable:
			return mime.MSGPACK
		}
	}
	return mime.JSON
}

// Encodes v in the format as the body of a request.
func encode(format mime.MIME, v any) (_ io.Reader, err error) {
	switch format {
	case mime.HONU:
		var data []byte
		if data, err = lani.Marshal(v.(lani.Encodable)); err != nil {
			return nil, fmt.Errorf("could not encode request as lani: %w", err)
		}
		return bytes.NewReader(data), nil

	case mime.MSGPACK:
		body := &bytes.Buffer{}
		if err = msgp.Encode(body, v.(msgp.Encodable)); err != nil {
			return nil, fmt.Errorf("could not encode request as msgpack: %w", err)
		}
		return body, nil

	default:
		body := &bytes.Buffer{}
		if err = json.NewEncoder(body).Encode(v); err != nil {
			return nil, fmt.Errorf("could not encode request as json: %w", err)
		}
		return body, nil
	}
}

// Decodes the body of a reply into v in the format of its Content-Type. A reply without
// a Content-Type is decoded as JSON. ErrUnexpectedContentType is returned if the
// Content-Type is not a format that v can be decoded from.
func decode(rep *http.Response, v any) (err error) {
	format := mime.JSON
	if contentType := strings.TrimSpace(rep.Header.Get("Content-Type")); contentType != "" {
		if format, err = mime.Parse(contentType); err != nil {
			return fmt.Errorf("%w: %q", ErrUnexpectedContentType, contentType)
		}
	}

	switch format {
	case mime.HONU:
		// A list is a sequence of frames, one per item.
		if frames, ok := v.(frameDecoder); ok {
			if err = frames.decodeFrames(rep.Body); err != nil {
				return fmt.Errorf("could not decode lani reply: %w", err)
			}
			return nil
		}

		decodable, ok := v.(lani.Decodable)
		if !ok {
			return fmt.Errorf("%w: %s", ErrUnexpectedContentType, format)
		}

		// lani.ReadFrom reads the frame size one byte at a time, so buffer the body.
		if _, err = lani.ReadFrom(bufio.NewReader(rep.Body), decodable); err != nil {
			return fmt.Errorf("could not decode lani reply: %w", err)
		}

	case mime.MSGPACK:
		// A list is a msgpack array of its items.
		if frames, ok := v.(frameDecoder); ok && frames.msgpackable() {
			if err = frames.decodeMsgpack(rep.Body); err != nil {
				return fmt.Errorf("could not decode msgpack reply: %w", err)
			}
			return nil
		}

		decodable, ok := v.(msgp.Decodable)
		if !ok {
			return fmt.Errorf("%w: %s", ErrUnexpectedContentType, format)
		}

		if err = msgp.Decode(rep.Body, decodable); err != nil {
			return fmt.Errorf("could not decode msgpack reply: %w", err)
		}

	case mime.JSON:
		if err = json.NewDecoder(rep.Body).Decode(v); err != nil {
			return fmt.Errorf("could not decode json reply: %w", err)
		}

	default:
		return fmt.Errorf("%w: %s", ErrUnexpectedContentType, format)
	}
	return nil
}

// A frameDecoder decodes a list reply: a sequence of lani frames rather than one, or a
// msgpack array if the items can be decoded from msgpack.
type frameDecoder interface {
	decodeFrames(body io.Reader) error
	decodeMsgpack(body io.Reader) error
	msgpackable() bool
}

// frameList is a list reply, such as the list of collections, which the server sends
// as a JSON or msgpack array or as a sequence of lani frames, one per item, until the
// end of the body (see render.Frames). T is the type of the items and P is a pointer to
// it; the list can be decoded from msgpack only if P is msgp.Decodable.
type frameList[T any, P interface {
	*T
	lani.Decodable
}] []P

// Decodes lani frames into the list until the end of the body.
func (f *frameList[T, P]) decodeFrames(body io.Reader) (err error) {
	// lani.ReadFrom reads the frame size one byte at a time, so buffer the body.
	reader := bufio.NewReader(body)
	for {
		if _, err = reader.Peek(1); errors.Is(err, io.EOF) {
			return nil
		}

		item := P(new(T))
		if _, err = lani.ReadFrom(reader, item); err != nil {
			return err
		}
		*f = append(*f, item)
	}
}

// Reports whether the items of the list can be decoded from msgpack.
func (f *frameList[T, P]) msgpackable() bool {
	_, ok := any(P(nil)).(msgp.Decodable)
	return ok
}

// Decodes a msgpack array into the list, which must be msgpackable.
func (f *frameList[T, P]) decodeMsgpack(body io.Reader) (err error) {
	reader := msgp.NewReader(body)

	var size uint32
	if size, err = reader.ReadArrayHeader(); err != nil {
		return err
	}

	*f = make([]P, 0, size)
	for range size {
		item := P(new(T))
		if err = any(item).(msgp.Decodable).DecodeMsg(reader); err != nil {
			return err
		}
		*f = append(*f, item)
	}
	return nil
}

// Returns the error of a reply whose status is not 2xx as an *errors.StatusError, with the
// reply decoded in the format of its Content-Type. If the body is not a reply that can
// be decoded, such as a plain text error from a proxy, the error is the status text.
// The reply's error details are the fields of the status error.
func decodeError(rep *http.Response) error {
	reply := &api.Reply{}
	if err := decode(rep, reply); err != nil || reply.Error == "" {
		reply.Error = http.StatusText(rep.StatusCode)
	}

	serr := &errors.StatusError{Code: rep.StatusCode, Message: reply.Error}
	for _, detail := range reply.ErrorDetail {
		if detail != nil {
			serr.Fields = append(serr.Fields, &errors.FieldError{Field: detail.Field, Issue: detail.Error})
		}
	}
	return serr
}
