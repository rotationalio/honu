package middleware

import (
	"net/http"

	"go.rtnl.ai/honu/pkg/tracing"
)

// The longest request ID that is accepted from a client. Honu clients send ULIDs (26
// characters), and UUIDs are 36, so this leaves room for other formats while keeping
// a client from filling the logs with a long header.
const maxRequestIDLength = 128

// RequestID identifies the request with the request ID that the client sent in the
// X-Request-ID header, or with a new request ID if the client did not send one or sent
// one that is not valid. The request ID is added to the request context, where the
// access log and handlers read it with tracing.RequestID, and is sent back to the
// client in the X-Request-ID response header.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := r.Header.Get(tracing.RequestIDHeader)
		if !validRequestID(requestID) {
			requestID = tracing.NewRequestID()
		}

		w.Header().Set(tracing.RequestIDHeader, requestID)
		next.ServeHTTP(w, r.WithContext(tracing.WithRequestID(r.Context(), requestID)))
	})
}

// A request ID from a client is valid if it is not empty, is no longer than
// maxRequestIDLength, and contains only visible ASCII characters, so that it cannot
// break a log line or a response header.
func validRequestID(requestID string) bool {
	if requestID == "" || len(requestID) > maxRequestIDLength {
		return false
	}

	for i := 0; i < len(requestID); i++ {
		if c := requestID[i]; c < '!' || c > '~' {
			return false
		}
	}
	return true
}
