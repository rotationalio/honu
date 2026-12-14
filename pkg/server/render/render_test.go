package render

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani/golden"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/ulid"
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

// A list whose items are msgpack encodable is rendered as a msgpack array in the
// order of the list, including an empty list.
func TestNegotiateMsgPackFrames(t *testing.T) {
	tests := []struct {
		name  string
		items []*metadata.Index
	}{
		{"Indexes", []*metadata.Index{
			{ID: ulid.MakeSecure(), Name: "band", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "band", Type: metadata.StringField}},
			{ID: ulid.MakeSecure(), Name: "species", Type: metadata.INDEX, Field: &metadata.Field{Name: "species", Type: metadata.StringField}},
		}},
		{"Empty", nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set(Accept, mime.MSGPACK.String())

			rec := httptest.NewRecorder()
			require.NoError(t, Negotiate(req).Render(http.StatusOK, rec, Frames[*metadata.Index](tc.items)), "the list must render as msgpack")
			require.Equal(t, http.StatusOK, rec.Code, "expected the status code to be written")
			require.Equal(t, mime.MSGPACK.ContentType(), rec.Header().Get(ContentType), "expected the msgpack content type")

			reader := msgp.NewReader(rec.Body)
			size, err := reader.ReadArrayHeader()
			require.NoError(t, err, "expected the body to be a msgpack array")
			require.Equal(t, uint32(len(tc.items)), size, "expected one array element per item")

			for _, expected := range tc.items {
				idx := &metadata.Index{}
				require.NoError(t, idx.DecodeMsg(reader), "expected each element to be an index")
				require.Equal(t, expected, idx, "expected the indexes in the order of the list")
			}

			_, err = reader.ReadByte()
			require.ErrorIs(t, err, io.EOF, "expected nothing after the array")
		})
	}
}
