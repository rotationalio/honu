package client_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
)

// Each value is sent and received in the client's format if it supports the format,
// and in JSON otherwise. The test server requires the expected Content-Type and Accept
// headers and echoes the body back, so a round trip checks encoding and decoding.
func TestNegotiate(t *testing.T) {
	status := func() any { return &api.StatusReply{Status: "ok", Uptime: "5s", Version: "1.0.0"} }
	collection := func() any { return &metadata.Collection{Name: "ducks", Permissions: 6, Flags: 1} }
	index := func() any {
		return &metadata.Index{Name: "band", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "band", Type: metadata.StringField}}
	}
	generic := func() any { return &map[string]string{"color": "green"} }

	tests := []struct {
		name     string
		format   mime.MIME
		value    func() any
		expected mime.MIME
	}{
		{name: "LaniStatus", format: mime.HONU, value: status, expected: mime.HONU},
		{name: "LaniCollection", format: mime.HONU, value: collection, expected: mime.HONU},
		{name: "LaniIndex", format: mime.HONU, value: index, expected: mime.HONU},
		{name: "LaniFallback", format: mime.HONU, value: generic, expected: mime.JSON},
		{name: "MsgPackStatus", format: mime.MSGPACK, value: status, expected: mime.MSGPACK},
		{name: "MsgPackCollection", format: mime.MSGPACK, value: collection, expected: mime.MSGPACK},
		{name: "MsgPackIndex", format: mime.MSGPACK, value: index, expected: mime.MSGPACK},
		{name: "MsgPackFallback", format: mime.MSGPACK, value: generic, expected: mime.JSON},
		{name: "JSONStatus", format: mime.JSON, value: status, expected: mime.JSON},
		{name: "JSONCollection", format: mime.JSON, value: collection, expected: mime.JSON},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Content-Type") != tc.expected.ContentType() || r.Header.Get("Accept") != tc.expected.String() {
					http.Error(w, "unexpected content type "+r.Header.Get("Content-Type")+" accepting "+r.Header.Get("Accept"), http.StatusExpectationFailed)
					return
				}

				body, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", r.Header.Get("Content-Type"))
				w.WriteHeader(http.StatusCreated)
				w.Write(body)
			}))

			cli, err := client.New(dsnFor(srv, client.TLSDisable), client.WithFormat(tc.format))
			require.NoError(t, err, "could not create the client")

			in, out := tc.value(), newEmpty(tc.value())
			require.NoError(t, cli.(*client.APIv1).Create(t.Context(), "/v1/echo", in, out), "expected the value to be sent and received as %s", tc.expected)
			require.Equal(t, in, out, "expected the value to round trip without loss")
		})
	}
}

// Error replies decode into an *errors.StatusError in whichever format the server used,
// with the error details of a validation error as its fields.
func TestErrorReplies(t *testing.T) {
	invalid := errors.ValidationError(nil, errors.MissingField("name"), errors.ReadOnlyField("id"))
	fields := errors.ValidationErrors{
		{Field: "name", Issue: "this field is required"},
		{Field: "id", Issue: "this field cannot be written by the user"},
	}

	tests := []struct {
		name    string
		format  mime.MIME
		handler http.HandlerFunc
		code    int
		message string
		fields  errors.ValidationErrors
	}{
		{name: "NotFoundLani", format: mime.HONU, handler: renderError(errors.ErrNoCollection), code: http.StatusNotFound, message: errors.ErrNoCollection.Message},
		{name: "ConflictLani", format: mime.HONU, handler: renderError(errors.ErrAlreadyExists), code: http.StatusConflict, message: errors.ErrAlreadyExists.Message},
		{name: "NotFoundMsgPack", format: mime.MSGPACK, handler: renderError(errors.ErrNoCollection), code: http.StatusNotFound, message: errors.ErrNoCollection.Message},
		{name: "NotFoundJSON", format: mime.JSON, handler: renderError(errors.ErrNoCollection), code: http.StatusNotFound, message: errors.ErrNoCollection.Message},
		{name: "ValidationLani", format: mime.HONU, handler: renderError(invalid), code: http.StatusBadRequest, message: "2 validation errors occurred", fields: fields},
		{name: "ValidationMsgPack", format: mime.MSGPACK, handler: renderError(invalid), code: http.StatusBadRequest, message: "2 validation errors occurred", fields: fields},
		{name: "ValidationJSON", format: mime.JSON, handler: renderError(invalid), code: http.StatusBadRequest, message: "2 validation errors occurred", fields: fields},
		{name: "PlainText", format: mime.HONU, handler: func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "upstream connect error", http.StatusBadGateway)
		}, code: http.StatusBadGateway, message: http.StatusText(http.StatusBadGateway)},
		{name: "NoBody", format: mime.HONU, handler: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}, code: http.StatusServiceUnavailable, message: http.StatusText(http.StatusServiceUnavailable)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var accepted string
			srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				accepted = r.Header.Get("Accept")
				tc.handler(w, r)
			}))

			cli, err := client.New(dsnFor(srv, client.TLSDisable), client.WithFormat(tc.format))
			require.NoError(t, err, "could not create the client")

			err = cli.(*client.APIv1).Delete(t.Context(), "/v1/db/reef/clct/ducks")
			require.Equal(t, tc.format.String(), accepted, "expected a request without a reply to accept the client's format")

			serr := &errors.StatusError{}
			require.True(t, errors.As(err, &serr), "expected the error reply as a status error")
			require.Equal(t, tc.code, serr.Code, "expected the status code of the reply")
			require.Equal(t, tc.message, serr.Message, "expected the error message of the reply")
			require.Equal(t, tc.fields, serr.Fields, "expected the error details of the reply as the fields")
		})
	}
}

// A successful reply in a content type that cannot be decoded into the value is an
// error rather than an empty value.
func TestUnexpectedContentType(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		value       any
	}{
		{name: "Text", contentType: "text/plain", value: &metadata.Collection{}},
		{name: "Unknown", contentType: "application/xml", value: &metadata.Collection{}},
		{name: "Malformed", contentType: "application/", value: &metadata.Collection{}},
		{name: "MsgPackIntoGeneric", contentType: "application/msgpack", value: &map[string]string{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.Write([]byte("ducks"))
			}))

			cli, err := client.New(dsnFor(srv, client.TLSDisable))
			require.NoError(t, err, "could not create the client")

			err = cli.(*client.APIv1).Retrieve(t.Context(), "/v1/db/reef/clct/ducks", tc.value)
			require.ErrorIs(t, err, client.ErrUnexpectedContentType, "expected the content type to be rejected")
		})
	}
}

func TestWithFormat(t *testing.T) {
	for _, format := range []mime.MIME{mime.HONU, mime.MSGPACK, mime.JSON} {
		_, err := client.New("honu://localhost:3264", client.WithFormat(format))
		require.NoError(t, err, "expected %s to be a supported format", format)
	}

	for _, format := range []mime.MIME{mime.UNKNOWN, mime.ANY, mime.TEXT, mime.OCTET_STREAM} {
		_, err := client.New("honu://localhost:3264", client.WithFormat(format))
		require.ErrorIs(t, err, client.ErrUnsupportedFormat, "expected %s not to be a supported format", format)
	}
}

// Returns a handler that renders the error as the server does, in the content type
// negotiated from the Accept header.
func renderError(err error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		render.Error(w, r, err)
	}
}

// Returns a new empty value of the same type as v, which must be a pointer.
func newEmpty(v any) any {
	switch v.(type) {
	case *api.StatusReply:
		return &api.StatusReply{}
	case *metadata.Collection:
		return &metadata.Collection{}
	case *metadata.Index:
		return &metadata.Index{}
	case *map[string]string:
		return &map[string]string{}
	default:
		panic("unhandled type")
	}
}
