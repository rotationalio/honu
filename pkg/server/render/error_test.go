package render

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
)

// An internal error whose message must never be sent to the client.
var errSecret = errors.New("bbolt: secret internal detail")

func TestErrorPlain(t *testing.T) {
	tests := []struct {
		name   string
		accept string
		decode func(io.Reader, *api.Reply) error
	}{
		{"json", "application/json", func(r io.Reader, reply *api.Reply) error { return json.NewDecoder(r).Decode(reply) }},
		{"lani", "application/honu+lani", decodeLaniReply},
		{"msgpack", "application/msgpack", decodeMsgPackReply},
		{"text", "text/plain", nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set(Accept, tc.accept)
			Error(w, r, errSecret)

			rep := w.Result()
			body, err := io.ReadAll(rep.Body)
			require.NoError(t, err, "could not read the response body")
			require.Equal(t, http.StatusInternalServerError, rep.StatusCode, "a plain error should be rendered as a 500")
			require.NotContains(t, string(body), "secret", "internal error details must never be sent to the client")

			if tc.decode == nil {
				require.Contains(t, string(body), errors.ErrInternal.Message, "the text reply should be the generic message")
				return
			}

			reply := &api.Reply{}
			require.NoError(t, tc.decode(bytes.NewReader(body), reply), "could not decode the error reply")
			require.False(t, reply.Success, "an error reply should not be successful")
			require.Equal(t, errors.ErrInternal.Message, reply.Error, "the reply should be the generic internal error")
		})
	}
}

// An IndexError, even when wrapped, must be sent with the code of its status error and
// a reply that names the index, rather than the generic reply of the status error.
func TestErrorIndex(t *testing.T) {
	cause := errors.New("another object already has the value of the unique index")
	err := errors.Fmt("could not create object: %w", errors.Index("email", errors.ErrUniqueConflict, cause))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set(Accept, "application/json")
	Error(w, r, err)

	rep := w.Result()
	require.Equal(t, http.StatusConflict, rep.StatusCode, "the code must be taken from the status error")

	reply := &api.Reply{}
	require.NoError(t, json.NewDecoder(rep.Body).Decode(reply), "could not decode the error reply")
	require.Equal(t, `index "email": another object already has the value of the unique index`, reply.Error, "the reply must name the index and the cause")
}

// Validation errors, even when wrapped, must be sent as a 400 that lists every invalid
// field in the error details, in each content type that carries the details.
func TestErrorValidation(t *testing.T) {
	err := errors.Fmt("could not create collection: %w", errors.ValidationError(nil, errors.MissingField("name"), errors.IncorrectField("indexes[0].field", "field type is not supported")))
	expected := api.ErrorDetail{
		{Field: "name", Error: "this field is required"},
		{Field: "indexes[0].field", Error: "field type is not supported"},
	}

	tests := []struct {
		name   string
		accept string
		decode func(io.Reader, *api.Reply) error
	}{
		{"json", "application/json", func(r io.Reader, reply *api.Reply) error { return json.NewDecoder(r).Decode(reply) }},
		{"lani", "application/honu+lani", decodeLaniReply},
		{"msgpack", "application/msgpack", decodeMsgPackReply},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.Header.Set(Accept, tc.accept)
			Error(w, r, err)

			rep := w.Result()
			require.Equal(t, http.StatusBadRequest, rep.StatusCode, "validation errors must be rendered as a 400")

			reply := &api.Reply{}
			require.NoError(t, tc.decode(rep.Body, reply), "could not decode the error reply")
			require.Equal(t, "2 validation errors occurred", reply.Error, "the message must count the invalid fields")
			require.Equal(t, expected, reply.ErrorDetail, "every invalid field must be listed with its issue")
		})
	}

	// A status error without fields has no error details.
	require.Nil(t, Reply(errors.ErrNoCollection).ErrorDetail, "a reply without invalid fields must not have error details")
}
