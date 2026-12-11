package render_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	honuerrors "go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/server/render"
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
			r.Header.Set(render.Accept, tc.accept)
			render.Error(w, r, errSecret)

			rep := w.Result()
			body, err := io.ReadAll(rep.Body)
			require.NoError(t, err, "could not read the response body")
			require.Equal(t, http.StatusInternalServerError, rep.StatusCode, "a plain error should be rendered as a 500")
			require.NotContains(t, string(body), "secret", "internal error details must never be sent to the client")

			if tc.decode == nil {
				require.Contains(t, string(body), honuerrors.ErrInternal.Reply.Error, "the text reply should be the generic message")
				return
			}

			reply := &api.Reply{}
			require.NoError(t, tc.decode(bytes.NewReader(body), reply), "could not decode the error reply")
			require.False(t, reply.Success, "an error reply should not be successful")
			require.Equal(t, honuerrors.ErrInternal.Reply.Error, reply.Error, "the reply should be the generic internal error")
		})
	}
}
