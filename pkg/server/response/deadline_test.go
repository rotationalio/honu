package response

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// deadlineWriter is a response writer that records the write deadline set on it, as
// the net/http response writers for HTTP/1.1 and HTTP/2 do.
type deadlineWriter struct {
	http.ResponseWriter
	deadline time.Time
}

func (w *deadlineWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func TestExtendWriteDeadline(t *testing.T) {
	t.Run("ThroughRecorder", func(t *testing.T) {
		dw := &deadlineWriter{ResponseWriter: httptest.NewRecorder()}
		w := &wrapper{New(dw)}

		before := time.Now()
		require.NoError(t, ExtendWriteDeadline(w, time.Minute), "expected the deadline to be set through the recorder and other wrappers")
		require.WithinRange(t, dw.deadline, before.Add(time.Minute), time.Now().Add(time.Minute), "expected the deadline to be d from now")
	})

	t.Run("NotSupported", func(t *testing.T) {
		err := ExtendWriteDeadline(New(httptest.NewRecorder()), time.Minute)
		require.ErrorIs(t, err, http.ErrNotSupported, "expected an error when the underlying writer cannot set a deadline")
	})
}
