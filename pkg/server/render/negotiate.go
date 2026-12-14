package render

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/mime"
)

const (
	defaultContentType = mime.JSON
)

func Negotiate(r *http.Request) Renderer {
	n := &negotiate{}
	accepted := Accepted(r)

	if len(accepted) == 0 {
		n.contentType = defaultContentType
		return n
	}

	// Find the first accept header that we can parse.
	for _, accept := range accepted {
		var err error
		if n.contentType, err = mime.Parse(accept); err == nil {
			if n.contentType == mime.ANY {
				n.contentType = defaultContentType
			}
			return n
		}
	}

	// Return UNKNOWN to cause a 406 error to be returned.
	return n
}

type negotiate struct {
	contentType mime.MIME
}

// Render writes obj in the negotiated content type. If obj cannot be written in that
// content type, a 406 Not Acceptable response is written instead, so that a client
// never receives an empty success response.
func (n *negotiate) Render(code int, w http.ResponseWriter, obj any) error {
	switch n.contentType {
	case mime.MSGPACK, mime.OCTET_STREAM:
		switch v := obj.(type) {
		case frameWriter:
			if v.msgpackable() {
				return v.writeMsgpack(code, w)
			}
		case msgp.Encodable:
			return MsgPack(code, w, v)
		}
		return notAcceptable(w, n.contentType, obj)
	case mime.HONU:
		switch v := obj.(type) {
		case frameWriter:
			return v.writeFrames(code, w)
		case lani.Encodable:
			return Lani(code, w, v)
		}
		return notAcceptable(w, n.contentType, obj)
	case mime.JSON, mime.ANY:
		return JSON(code, w, obj)
	case mime.UNKNOWN:
		// Return a 406 Not Acceptable HTTP code to the user
		return JSON(http.StatusNotAcceptable, w, Reply(errors.ErrNotAcceptable))
	default:
		return fmt.Errorf("unhandled mimetype %s", n.contentType)
	}
}

func Accepted(r *http.Request) []string {
	if headers, ok := r.Header[Accept]; ok {
		out := make([]string, 0)
		for _, header := range headers {
			out = append(out, ParseAccept(header)...)
		}
		return out
	}
	return nil
}

func ParseAccept(acceptHeader string) []string {
	parts := strings.Split(acceptHeader, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		// Remove any extensions from the mediatype
		if i := strings.IndexByte(part, ';'); i > 0 {
			part = part[:i]
		}
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// Writes a 406 Not Acceptable response because obj cannot be written in the negotiated
// content type, and logs it because it means the route does not support a content type
// that the server negotiates. The reply is written in the negotiated content type, so
// that the client can decode it.
func notAcceptable(w http.ResponseWriter, contentType mime.MIME, obj any) error {
	logger.Warn("object cannot be rendered in the negotiated content type", slog.String("type", fmt.Sprintf("%T", obj)), slog.String("content_type", contentType.String()))

	reply := Reply(errors.ErrNotAcceptable)
	switch contentType {
	case mime.MSGPACK, mime.OCTET_STREAM:
		return MsgPack(http.StatusNotAcceptable, w, reply)
	case mime.HONU:
		return Lani(http.StatusNotAcceptable, w, reply)
	default:
		return JSON(http.StatusNotAcceptable, w, reply)
	}
}
