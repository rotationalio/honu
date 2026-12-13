package render

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani/golden"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
)

func TestText(t *testing.T) {
	w := httptest.NewRecorder()
	err := Text(http.StatusOK, w, "hello world")
	require.NoError(t, err, "could not render text")

	rep := w.Result()
	require.Equal(t, http.StatusOK, rep.StatusCode, "unexpected status code")
	require.Equal(t, mime.TEXT.ContentType(), rep.Header.Get(ContentType), "unexpected content type")

	body, _ := io.ReadAll(rep.Body)
	require.Equal(t, "hello world\n", string(body))
}

func TestTextf(t *testing.T) {
	w := httptest.NewRecorder()
	err := Textf(http.StatusAccepted, w, "hello %s", "bobby")
	require.NoError(t, err, "could not render text")

	rep := w.Result()
	require.Equal(t, http.StatusAccepted, rep.StatusCode, "unexpected status code")
	require.Equal(t, mime.TEXT.ContentType(), rep.Header.Get(ContentType), "unexpected content type")

	body, _ := io.ReadAll(rep.Body)
	require.Equal(t, "hello bobby", string(body))
}

func TestMsgPack(t *testing.T) {
	w := httptest.NewRecorder()
	out := &api.StatusReply{Status: "foo"}
	err := MsgPack(http.StatusCreated, w, out)
	require.NoError(t, err, "could not render msgpack")

	rep := w.Result()
	require.Equal(t, http.StatusCreated, rep.StatusCode, "unexpected status code")
	require.Equal(t, mime.MSGPACK.ContentType(), rep.Header.Get(ContentType), "unexpected content type")

	body, _ := io.ReadAll(rep.Body)
	expected, _ := out.MarshalMsg(nil)
	require.Equal(t, expected, body)
}

func TestJSON(t *testing.T) {
	w := httptest.NewRecorder()
	out := &api.StatusReply{Status: "foo"}
	err := JSON(http.StatusOK, w, out)
	require.NoError(t, err, "could not render json")

	rep := w.Result()
	require.Equal(t, http.StatusOK, rep.StatusCode, "unexpected status code")
	require.Equal(t, mime.JSON.ContentType(), rep.Header.Get(ContentType), "unexpected content type")

	body, _ := io.ReadAll(rep.Body)
	expected, _ := json.Marshal(out)
	expected = append(expected, '\n')
	require.Equal(t, expected, body)
}

// Renders each collection list golden vector as the collection list route does, and
// checks that the server sends the bytes of the vector in lani and its JSON in JSON.
func TestFramesGoldenVectors(t *testing.T) {
	tests := []struct {
		accept string
		check  func(t *testing.T, vector golden.Vector, body []byte)
	}{
		{mime.HONU.String(), func(t *testing.T, vector golden.Vector, body []byte) {
			expected, err := vector.Encode()
			require.NoError(t, err, "the vector must encode")
			require.Equal(t, hex.EncodeToString(expected), hex.EncodeToString(body), "the server must send the bytes of the golden vector")
		}},
		{mime.JSON.String(), func(t *testing.T, vector golden.Vector, body []byte) {
			expected, err := vector.JSON()
			require.NoError(t, err, "the vector must be described in JSON")
			require.JSONEq(t, string(expected), string(body), "the server must send the JSON of the golden vector")
		}},
	}

	for _, vector := range golden.Vectors() {
		if vector.Type != golden.TypeCollectionList {
			continue
		}

		for _, tc := range tests {
			t.Run(vector.Name+"/"+tc.accept, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/v1/collections", nil)
				req.Header.Set("Accept", tc.accept)

				rec := httptest.NewRecorder()
				frames := Frames[*metadata.Collection](vector.Value.([]*metadata.Collection))
				require.NoError(t, Negotiate(req).Render(http.StatusOK, rec, frames), "the list must render")
				tc.check(t, vector, rec.Body.Bytes())
			})
		}
	}
}
