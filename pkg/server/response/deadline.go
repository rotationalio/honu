package response

import (
	"net/http"
	"time"
)

// ExtendWriteDeadline sets the deadline for writing the response to d from now. The
// server's write timeout (HONU_WRITE_TIMEOUT) starts when the request is read, so a
// handler that streams its response, such as a list or a replication stream, would
// otherwise be cut off when the timeout ends, however actively it is writing.
//
// A streaming handler extends the deadline before each frame or batch that it writes,
// so the stream runs as long as it keeps making progress, and is still cut off if a
// single write stalls for longer than d:
//
//	rc := http.NewResponseController(w)
//	for frame := range frames {
//		if err := response.ExtendWriteDeadline(w, writeTimeout); err != nil {
//			return err
//		}
//		if _, err := w.Write(frame); err != nil {
//			return err
//		}
//		if err := rc.Flush(); err != nil {
//			return err
//		}
//	}
//
// The deadline is set on the connection for HTTP/1.1 and on the stream for HTTP/2,
// through the response writers in the handler chain, which must implement Unwrap as
// Recorder does. It returns an error that wraps http.ErrNotSupported if the underlying
// writer cannot set a deadline.
func ExtendWriteDeadline(w http.ResponseWriter, d time.Duration) error {
	return http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
}
