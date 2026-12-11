package render_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/api/v1"
	honuerrors "go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/ulid"
)

func TestLani(t *testing.T) {
	w := httptest.NewRecorder()
	out := &metadata.Collection{ID: ulid.MakeSecure(), Name: "ducks"}
	require.NoError(t, render.Lani(http.StatusCreated, w, out), "could not render the collection as lani")

	rep := w.Result()
	require.Equal(t, http.StatusCreated, rep.StatusCode, "expected the status code to be written")
	require.Equal(t, mime.HONU.ContentType(), rep.Header.Get(render.ContentType), "expected the lani content type")

	body, _ := io.ReadAll(rep.Body)
	expected, err := lani.Marshal(out)
	require.NoError(t, err, "could not marshal the expected frame")
	require.Equal(t, expected, body, "expected the body to be exactly one lani frame")
}

func TestNegotiateLani(t *testing.T) {
	negotiate := func(accept string) render.Renderer {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(render.Accept, accept)
		return render.Negotiate(r)
	}

	collections := []*metadata.Collection{
		{ID: ulid.MakeSecure(), Name: "ducks"},
		{ID: ulid.MakeSecure(), Name: "geese"},
		{ID: ulid.MakeSecure(), Name: "swans"},
	}

	// Reads lani frames from the body until it ends.
	readFrames := func(t *testing.T, body io.Reader) (out []*metadata.Collection) {
		t.Helper()
		reader := bufio.NewReader(body)
		for {
			c := &metadata.Collection{}
			_, err := lani.ReadFrom(reader, c)
			if errors.Is(err, io.EOF) {
				return out
			}
			require.NoError(t, err, "could not read a lani frame from the body")
			out = append(out, c)
		}
	}

	t.Run("Single", func(t *testing.T) {
		w := httptest.NewRecorder()
		require.NoError(t, negotiate("application/honu+lani").Render(http.StatusOK, w, collections[0]), "could not render the collection")

		rep := w.Result()
		require.Equal(t, http.StatusOK, rep.StatusCode, "expected the status code to be written")
		require.Equal(t, mime.HONU.ContentType(), rep.Header.Get(render.ContentType), "expected the lani content type")

		frames := readFrames(t, rep.Body)
		require.Len(t, frames, 1, "expected one frame for a single collection")
		require.Equal(t, collections[0].ID, frames[0].ID, "expected the frame to hold the rendered collection")
	})

	t.Run("Frames", func(t *testing.T) {
		w := httptest.NewRecorder()
		require.NoError(t, negotiate("application/honu+lani").Render(http.StatusOK, w, render.Frames[*metadata.Collection](collections)), "could not render the collections")

		rep := w.Result()
		require.Equal(t, http.StatusOK, rep.StatusCode, "expected the status code to be written")
		require.Equal(t, mime.HONU.ContentType(), rep.Header.Get(render.ContentType), "expected the lani content type")

		frames := readFrames(t, rep.Body)
		require.Len(t, frames, len(collections), "expected one frame per collection")
		for i, c := range collections {
			require.Equal(t, c.ID, frames[i].ID, "expected the frames to be in the order of the list")
		}
	})

	t.Run("EmptyFrames", func(t *testing.T) {
		w := httptest.NewRecorder()
		require.NoError(t, negotiate("application/honu+lani").Render(http.StatusOK, w, render.Frames[*metadata.Collection](nil)), "could not render an empty list")

		rep := w.Result()
		require.Equal(t, http.StatusOK, rep.StatusCode, "expected an empty list to be a success")
		require.Empty(t, readFrames(t, rep.Body), "expected no frames for an empty list")
	})

	t.Run("FramesJSON", func(t *testing.T) {
		w := httptest.NewRecorder()
		require.NoError(t, negotiate("application/json").Render(http.StatusOK, w, render.Frames[*metadata.Collection](collections)), "could not render the collections as JSON")

		var out []*metadata.Collection
		require.NoError(t, json.NewDecoder(w.Result().Body).Decode(&out), "expected the list to render as a JSON array")
		require.Len(t, out, len(collections), "expected every collection in the JSON array")
	})

	// Regression: an object that could not be written in the negotiated content type
	// returned an error without writing anything, so the client received an empty 200.
	// The 406 reply is written in the negotiated content type so the client can read it.
	t.Run("NotAcceptable", func(t *testing.T) {
		tests := []struct {
			name   string
			accept string
			obj    any
			decode func(io.Reader, *api.Reply) error
		}{
			{"lani", "application/honu+lani", &struct{ Name string }{"ducks"}, decodeLaniReply},
			{"msgpack", "application/msgpack", collections[0], decodeMsgPackReply},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				require.NoError(t, negotiate(tc.accept).Render(http.StatusOK, w, tc.obj), "expected a 406 response to be written")

				rep := w.Result()
				require.Equal(t, http.StatusNotAcceptable, rep.StatusCode, "expected a 406 instead of an empty success response")
				require.Equal(t, tc.accept, rep.Header.Get(render.ContentType), "expected the 406 reply in the negotiated content type")

				reply := &api.Reply{}
				require.NoError(t, tc.decode(rep.Body, reply), "expected the 406 reply to decode in the negotiated content type")
				require.Equal(t, api.NotAcceptable.Error, reply.Error, "expected the not acceptable error in the body")
			})
		}
	})
}

// A client that accepts lani receives error replies as lani frames.
func TestErrorLani(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(render.Accept, "application/honu+lani")
	render.Error(w, r, honuerrors.ErrNoCollection)

	rep := w.Result()
	require.Equal(t, http.StatusNotFound, rep.StatusCode, "expected the status code of the error")
	require.Equal(t, mime.HONU.ContentType(), rep.Header.Get(render.ContentType), "expected the error to be written as lani")

	reply := &api.Reply{}
	require.NoError(t, decodeLaniReply(rep.Body, reply), "expected the error body to be one lani frame")
	require.False(t, reply.Success, "expected the error reply not to be successful")
	require.Equal(t, "collection with specified ID or name does not exist", reply.Error, "expected the error message in the body")
}

// Decodes a reply from a body that must be exactly one lani frame.
func decodeLaniReply(body io.Reader, reply *api.Reply) error {
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	return lani.Unmarshal(data, reply)
}

// Decodes a reply from a msgpack body.
func decodeMsgPackReply(body io.Reader, reply *api.Reply) error {
	return reply.DecodeMsg(msgp.NewReader(body))
}
