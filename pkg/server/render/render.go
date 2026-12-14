package render

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/mime"
)

type Renderer interface {
	Render(code int, w http.ResponseWriter, obj any) error
}

// Header keys for http requests and responses
const (
	Accept              = "Accept"
	ContentType         = "Content-Type"
	ContentLength       = "Content-Length"
	XContentTypeOptions = "X-Content-Type-Options"
)

// Content type values
var (
	plainContentType   = mime.TEXT.ContentType()
	msgpackContentType = mime.MSGPACK.ContentType()
	jsonContentType    = mime.JSON.ContentType()
	laniContentType    = mime.HONU.ContentType()
)

func Text(code int, w http.ResponseWriter, text string) error {
	w.Header().Set(ContentType, plainContentType)
	w.WriteHeader(code)

	fmt.Fprintln(w, text)
	return nil
}

func Textf(code int, w http.ResponseWriter, text string, a ...any) error {
	w.Header().Set(ContentType, plainContentType)
	w.WriteHeader(code)

	fmt.Fprintf(w, text, a...)
	return nil
}

// MsgPack marshals the given interface object to the binary MessagePack representation
// and writes it to the response with the correct ContentType
func MsgPack(code int, w http.ResponseWriter, obj msgp.Encodable) error {
	w.Header().Set(ContentType, msgpackContentType)
	w.WriteHeader(code)

	// Create a buffered encodable stream to prevent additional allocations.
	wm := msgp.NewWriter(w)
	if err := obj.EncodeMsg(wm); err != nil {
		return err
	}

	// Ensure the message is flushed to the underlying writer
	return wm.Flush()
}

// JSON marshals the given interface object and writes it with the correct ContentType.
func JSON(code int, w http.ResponseWriter, obj any) error {
	w.Header().Set(ContentType, jsonContentType)
	w.WriteHeader(code)

	if err := json.NewEncoder(w).Encode(obj); err != nil {
		return err
	}
	return nil
}

// Lani writes obj as a single lani frame. The object is encoded before anything is
// written, so that if it cannot be encoded the caller can still write an error.
func Lani(code int, w http.ResponseWriter, obj lani.Encodable) error {
	data, err := lani.Marshal(obj)
	if err != nil {
		return err
	}

	w.Header().Set(ContentType, laniContentType)
	w.WriteHeader(code)
	_, err = w.Write(data)
	return err
}

// Frames is a list that is rendered as an array in JSON and msgpack and as a stream of
// lani frames, one frame per item, in lani. Clients read the frames until the end of
// the response body. The list can be rendered in msgpack only if T is a msgp.Marshaler.
type Frames[T lani.Encodable] []T

// Writes each item of the list as a lani frame. The status code is written before the
// first item is encoded, so if an item cannot be encoded the response is cut short and
// the error is returned.
func (f Frames[T]) writeFrames(code int, w http.ResponseWriter) error {
	w.Header().Set(ContentType, laniContentType)
	w.WriteHeader(code)

	for _, item := range f {
		if _, err := lani.WriteTo(w, item); err != nil {
			return err
		}
	}
	return nil
}

// Reports whether the items of the list can be encoded in msgpack. The check uses the
// item type rather than the items, so that an empty list has the same answer.
func (f Frames[T]) msgpackable() bool {
	var item T
	_, ok := any(item).(msgp.Marshaler)
	return ok
}

// Writes the list as a msgpack array, which must be msgpackable. The array is encoded
// before anything is written, so that if an item cannot be encoded the caller can
// still write an error.
func (f Frames[T]) writeMsgpack(code int, w http.ResponseWriter) (err error) {
	data := msgp.AppendArrayHeader(nil, uint32(len(f)))
	for _, item := range f {
		if data, err = any(item).(msgp.Marshaler).MarshalMsg(data); err != nil {
			return err
		}
	}

	w.Header().Set(ContentType, msgpackContentType)
	w.WriteHeader(code)
	_, err = w.Write(data)
	return err
}

// frameWriter is implemented by every Frames type, so that a Frames of any item type
// can be rendered by Negotiate.
type frameWriter interface {
	writeFrames(code int, w http.ResponseWriter) error
	writeMsgpack(code int, w http.ResponseWriter) error
	msgpackable() bool
}
