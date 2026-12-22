package response

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRecorder(t *testing.T) {
	tests := []struct {
		name    string
		handler func(w http.ResponseWriter)
		started bool
		status  int
		written int64
		body    string
		hints   bool // httptest.ResponseRecorder keeps a 1xx code as its final code
	}{
		{
			name:    "no writes",
			handler: func(w http.ResponseWriter) {},
			started: false,
			status:  http.StatusOK,
		},
		{
			name: "header only",
			handler: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusNoContent)
			},
			started: true,
			status:  http.StatusNoContent,
		},
		{
			name: "write without header",
			handler: func(w http.ResponseWriter) {
				w.Write([]byte("hello"))
			},
			started: true,
			status:  http.StatusOK,
			written: 5,
			body:    "hello",
		},
		{
			name: "header and writes",
			handler: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusCreated)
				w.Write([]byte("hello "))
				w.Write([]byte("world"))
			},
			started: true,
			status:  http.StatusCreated,
			written: 11,
			body:    "hello world",
		},
		{
			name: "second header ignored",
			handler: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusBadRequest)
				w.WriteHeader(http.StatusInternalServerError)
			},
			started: true,
			status:  http.StatusBadRequest,
		},
		{
			name: "informational header does not start",
			handler: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusEarlyHints)
			},
			started: false,
			status:  http.StatusOK,
		},
		{
			name: "informational then final header",
			handler: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusEarlyHints)
				w.WriteHeader(http.StatusAccepted)
			},
			started: true,
			status:  http.StatusAccepted,
			hints:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			rec := New(rr)
			tc.handler(rec)

			require.Equal(t, tc.started, rec.Started(), "the recorder should report whether the final status was sent")
			require.Equal(t, tc.status, rec.Status(), "the recorder should report the final status code")
			require.Equal(t, tc.written, rec.Written(), "the recorder should count the bytes written to the body")
			require.Equal(t, tc.body, rr.Body.String(), "the recorder should pass the body through to the underlying writer")
			if tc.started && !tc.hints {
				require.Equal(t, tc.status, rr.Code, "the recorder should pass the status through to the underlying writer")
			}
		})
	}
}

func TestRecorderEarlyHints(t *testing.T) {
	var rec *Recorder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec = New(w)
		rec.Header().Set("Link", "</style.css>; rel=preload")
		rec.WriteHeader(http.StatusEarlyHints)
		rec.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)

	rep, err := srv.Client().Get(srv.URL)
	require.NoError(t, err, "expected no error making request")
	rep.Body.Close()

	require.Equal(t, http.StatusAccepted, rep.StatusCode, "the client should receive the final status after the early hints")
	require.Equal(t, http.StatusAccepted, rec.Status(), "the recorder should record the final status, not the early hints")
}

func TestRecorderDuration(t *testing.T) {
	rec := New(httptest.NewRecorder())
	time.Sleep(5 * time.Millisecond)
	require.GreaterOrEqual(t, rec.Duration(), 5*time.Millisecond, "the duration should measure the time since the recorder was created")
}

func TestRecorderUnwrap(t *testing.T) {
	rr := httptest.NewRecorder()
	rec := New(rr)
	require.Same(t, rr, rec.Unwrap(), "unwrap should return the underlying response writer")

	err := http.NewResponseController(rec).Flush()
	require.NoError(t, err, "the response controller should reach the underlying flusher through unwrap")
	require.True(t, rr.Flushed, "the underlying writer should have been flushed")
}

// wrapper is a response writer that wraps another, as other middleware might.
type wrapper struct {
	http.ResponseWriter
}

func (w *wrapper) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestFind(t *testing.T) {
	rec := New(httptest.NewRecorder())

	tests := []struct {
		name     string
		w        http.ResponseWriter
		expected *Recorder
	}{
		{"nil writer", nil, nil},
		{"no recorder", httptest.NewRecorder(), nil},
		{"wrapper without recorder", &wrapper{httptest.NewRecorder()}, nil},
		{"recorder", rec, rec},
		{"wrapped recorder", &wrapper{rec}, rec},
		{"doubly wrapped recorder", &wrapper{&wrapper{rec}}, rec},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Same(t, tc.expected, Find(tc.w), "find recorder should return the recorder in the chain of writers, if any")
		})
	}
}

func TestRecord(t *testing.T) {
	t.Run("installs recorder", func(t *testing.T) {
		var found *Recorder
		h := Record(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			found = Find(w)
			w.WriteHeader(http.StatusTeapot)
		}))

		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		require.NotNil(t, found, "record should install a recorder for the handler")
		require.Equal(t, http.StatusTeapot, found.Status(), "the installed recorder should record the handler's status")
	})

	t.Run("reuses recorder", func(t *testing.T) {
		outer := New(httptest.NewRecorder())

		var found http.ResponseWriter
		h := Record(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			found = w
		}))

		h.ServeHTTP(&wrapper{outer}, httptest.NewRequest(http.MethodGet, "/", nil))
		require.Same(t, outer, Find(found), "record should reuse an existing recorder rather than install a second one")
		_, isRecorder := found.(*Recorder)
		require.False(t, isRecorder, "record should pass the original writer through when a recorder exists")
	})
}

func TestRecorderPattern(t *testing.T) {
	rec := New(httptest.NewRecorder())
	require.Empty(t, rec.Pattern(), "expected no pattern before the request matches a route")

	rec.SetPattern("GET /v1/collections/{collectionID}")
	require.Equal(t, "GET /v1/collections/{collectionID}", rec.Pattern(), "expected the recorder to return the pattern the server recorded")
}

func TestRecorderSubject(t *testing.T) {
	rec := New(httptest.NewRecorder())
	require.Empty(t, rec.Subject(), "expected no subject before a token authenticates the request")

	rec.SetSubject("01JABCDEFGHJKMNPQRSTVWXYZ0")
	require.Equal(t, "01JABCDEFGHJKMNPQRSTVWXYZ0", rec.Subject(), "expected the recorder to return the subject the server recorded")
}
