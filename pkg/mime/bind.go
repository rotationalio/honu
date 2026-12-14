package mime

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
)

const (
	// Maximum size in bytes for non-document payload: 10MiB
	MaxPayloadSize = 1.049e+7

	// Content Type header key
	ContentType = "Content-Type"
)

// Bind reads the request body into the destination structure, using the Content-Type
// header to determine how to decode the body. If the Content-Type is not set, a 415
// error is returned. The request body is limited to MaxPayloadSize to prevent abuse.
func Bind(w http.ResponseWriter, r *http.Request, dst any) (err error) {
	// Determine the content type of the request sent by the client.
	var mime MIME
	contentType := r.Header.Get(ContentType)
	if mime, err = Parse(contentType); err != nil {
		return errors.Status(http.StatusUnsupportedMediaType, err)
	}

	// Create a maximum bytes reader to prevent abuse.
	r.Body = http.MaxBytesReader(w, r.Body, MaxPayloadSize)
	defer r.Body.Close()

	switch mime {
	case JSON:
		return bindJSON(r.Body, dst)
	case MSGPACK:
		return bindMsgPack(r.Body, dst)
	case HONU:
		return bindLani(r.Body, dst)
	default:
		return errors.Status(http.StatusUnsupportedMediaType, "unsupported content type for request body")
	}
}

// Bind the JSON payload from the request to the destination structure. This method
// requires that the Content-Type header is set to application/json. If the header
// is not set, or if the content type is not application/json, an error is returned.
func BindJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	return bind(JSON, bindJSON, w, r, dst)
}

// Bind the MessagePack payload from the request to the destination structure. This method
// requires that the Content-Type header is set to application/msgpack. If the header
// is not set, or if the content type is not application/msgpack, an error is returned.
func BindMsgPack(w http.ResponseWriter, r *http.Request, dst any) error {
	return bind(MSGPACK, bindMsgPack, w, r, dst)
}

// Bind the lani payload from the request to the destination structure. This method
// requires that the Content-Type header is set to application/honu+lani. If the header
// is not set, or if the content type is not application/honu+lani, an error is
// returned. The payload must be exactly one lani frame.
func BindLani(w http.ResponseWriter, r *http.Request, dst any) error {
	return bind(HONU, bindLani, w, r, dst)
}

// Universal bind function to make the type-specific binders easier to implement.
func bind(contentType MIME, binder binder, w http.ResponseWriter, r *http.Request, dst any) (err error) {
	// Determine the content type of the request sent by the client.
	var mime MIME
	if mime, err = Parse(r.Header.Get(ContentType)); err != nil {
		return errors.Status(http.StatusUnsupportedMediaType, err)
	}

	if mime != contentType {
		return errors.Statusf(http.StatusUnsupportedMediaType, "content type %s required for this endpoint", contentType)
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxPayloadSize)
	defer r.Body.Close()

	return binder(r.Body, dst)
}

type binder func(io.Reader, any) error

func bindJSON(body io.Reader, dst any) error {
	// Create the JSON decoder
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()

	// Decode the JSON data and handle any errors
	if err := decoder.Decode(&dst); err != nil {
		var (
			syntaxError *json.SyntaxError
			typeError   *json.UnmarshalTypeError
			maxBytes    *http.MaxBytesError
		)

		switch {
		case errors.As(err, &syntaxError):
			return errors.Statusf(http.StatusBadRequest, "request body contains badly-formed JSON (at position %d)", syntaxError.Offset)

		case errors.Is(err, io.ErrUnexpectedEOF):
			return errors.Status(http.StatusBadRequest, "request body contains badly-formed JSON")

		case errors.As(err, &typeError):
			return errors.Statusf(http.StatusBadRequest, "request body contains an invalid value for field %q at position %d", typeError.Field, typeError.Offset)

		case strings.HasPrefix(err.Error(), "json: unknown field "):
			fieldName := strings.TrimPrefix(err.Error(), "json: unknown field ")
			return errors.Statusf(http.StatusBadRequest, "request body contains unknown field %s", fieldName)

		case errors.Is(err, io.EOF):
			return ErrEmptyBody

		case errors.As(err, &maxBytes):
			return ErrBodyTooLarge

		default:
			// Any other error comes from the UnmarshalJSON method of a field's type that
			// rejects a value, such as an unknown algorithm or index type (sc-42114).
			return errors.Statusf(http.StatusBadRequest, "request body contains an invalid value: %s", err)
		}
	}

	// Ensure the request body only contains a single JSON object
	if err := decoder.Decode(&struct{}{}); err != nil && !errors.Is(err, io.EOF) {
		return errors.Status(http.StatusBadRequest, "request body must contain a single JSON object")
	}
	return nil
}

func bindMsgPack(body io.Reader, dst any) error {
	decodable, ok := dst.(msgp.Decodable)
	if !ok {
		return ErrNotMsgPackDecodable
	}

	// Create a new MessagePack decoder
	decoder := msgp.NewReader(body)
	if err := decodable.DecodeMsg(decoder); err != nil {
		var maxBytes *http.MaxBytesError

		switch {
		case errors.Is(err, io.EOF):
			return ErrEmptyBody

		case errors.As(err, &maxBytes):
			return ErrBodyTooLarge

		default:
			return errors.Status(http.StatusBadRequest, err)
		}
	}

	return nil
}

// Bind a lani payload, which must be exactly one lani frame, to the destination, which
// must implement lani.Decodable.
func bindLani(body io.Reader, dst any) error {
	decodable, ok := dst.(lani.Decodable)
	if !ok {
		return ErrNotLaniDecodable
	}

	// lani.ReadFrom reads the frame size one byte at a time, so buffer the body.
	reader := bufio.NewReader(body)
	if _, err := lani.ReadFrom(reader, decodable); err != nil {
		var maxBytes *http.MaxBytesError

		switch {
		case errors.Is(err, io.EOF):
			return ErrEmptyBody

		case errors.As(err, &maxBytes):
			return ErrBodyTooLarge

		default:
			return errors.Status(http.StatusBadRequest, err)
		}
	}

	// Ensure the request body only contains a single lani frame.
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		return ErrLaniSingleFrame
	}
	return nil
}
