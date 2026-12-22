package response

import (
	"net/http"
	"time"
)

// Recorder wraps an http.ResponseWriter to record the status code and the number of
// bytes written in the response, when the request started, and the route pattern that
// the request matched. It is created once per request at the root of the handler chain
// by Record, so that middleware outside of a handler can read what the handler wrote
// after it returns.
//
// The route pattern is recorded here rather than read from r.Pattern, because the
// router sets r.Pattern on the request that it receives, and a middleware that adds a
// value to the context, such as the request ID, passes a copy of the request on, so
// middleware outside of it would never see the pattern.
//
// Recorder implements Unwrap so that http.ResponseController can reach the underlying
// writer to flush or to set deadlines.
type Recorder struct {
	http.ResponseWriter
	status  int
	written int64
	start   time.Time
	pattern string
	subject string
}

// New wraps w and starts the request timer.
func New(w http.ResponseWriter) *Recorder {
	return &Recorder{ResponseWriter: w, start: time.Now()}
}

// Find returns the Recorder that w is or wraps, following Unwrap methods, or nil if
// there is no recorder in the chain of writers.
func Find(w http.ResponseWriter) *Recorder {
	for w != nil {
		if rec, ok := w.(*Recorder); ok {
			return rec
		}

		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = u.Unwrap()
	}
	return nil
}

// Record installs a Recorder for the request, unless the response writer
// already has one, so that every handler and middleware after it share one recorder.
func Record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if Find(w) == nil {
			w = New(w)
		}
		next.ServeHTTP(w, r)
	})
}

// WriteHeader records the status code of the response before sending it. Only the
// first final status code is recorded, matching net/http, which ignores later calls.
// Informational (1xx) status codes other than 101 Switching Protocols may be sent
// before the final status code, so they do not start the response.
func (rec *Recorder) WriteHeader(code int) {
	if rec.status == 0 && (code >= 200 || code == http.StatusSwitchingProtocols) {
		rec.status = code
	}
	rec.ResponseWriter.WriteHeader(code)
}

// Write records the number of bytes written to the response body. As with net/http,
// a write before WriteHeader sends a 200 OK status.
func (rec *Recorder) Write(b []byte) (int, error) {
	if rec.status == 0 {
		rec.WriteHeader(http.StatusOK)
	}

	n, err := rec.ResponseWriter.Write(b)
	rec.written += int64(n)
	return n, err
}

// Unwrap returns the underlying response writer for http.ResponseController.
func (rec *Recorder) Unwrap() http.ResponseWriter {
	return rec.ResponseWriter
}

// Started reports whether the status code of the response has been sent. Once it has,
// the status cannot be changed, so an error must be logged rather than rendered.
func (rec *Recorder) Started() bool {
	return rec.status != 0
}

// Status returns the status code of the response. If nothing has been written, it
// returns 200 OK, which net/http sends when a handler returns without writing.
func (rec *Recorder) Status() int {
	if rec.status == 0 {
		return http.StatusOK
	}
	return rec.status
}

// Written returns the number of bytes written to the response body.
func (rec *Recorder) Written() int64 {
	return rec.written
}

// SetPattern records the route pattern that the request matched, such as
// "GET /v1/db/{db}/clct/{clct}". It is called by the server when the router
// matches a route.
func (rec *Recorder) SetPattern(pattern string) {
	rec.pattern = pattern
}

// Pattern returns the route pattern that the request matched, or an empty string if it
// matched no route.
func (rec *Recorder) Pattern() string {
	return rec.pattern
}

// SetSubject records the subject of the token that authenticated the request, which is
// the ID of the user. It is called by the authentication middleware.
func (rec *Recorder) SetSubject(subject string) {
	rec.subject = subject
}

// Subject returns the subject of the token that authenticated the request, or an empty
// string if the request was not authenticated.
func (rec *Recorder) Subject() string {
	return rec.subject
}

// Duration returns the time since the recorder was created at the start of the
// request. Read after the handler returns, it is the duration of the request.
func (rec *Recorder) Duration() time.Duration {
	return time.Since(rec.start)
}
