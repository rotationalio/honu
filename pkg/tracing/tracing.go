// Package tracing carries the values that identify a request as it passes between
// clients and servers, such as the request ID. It is shared by the API client, which
// sends the request ID, and the server, which reads it and records it in its logs.
package tracing

import (
	"context"

	"go.rtnl.ai/ulid"
)

// RequestIDHeader is the HTTP header that carries the request ID.
const RequestIDHeader = "X-Request-ID"

// Context keys are unexported so that only this package can set or read the values.
type contextKey uint8

const (
	contextKeyUnknown contextKey = iota
	contextKeyRequestID
)

var contextKeyNames = []string{"unknown", "requestID"}

// String returns a readable name for the context key for easier debugging.
func (c contextKey) String() string {
	if int(c) < len(contextKeyNames) {
		return contextKeyNames[c]
	}
	return contextKeyNames[contextKeyUnknown]
}

// WithRequestID returns a copy of the parent context that carries the request ID.
func WithRequestID(parent context.Context, requestID string) context.Context {
	return context.WithValue(parent, contextKeyRequestID, requestID)
}

// RequestID returns the request ID carried by the context. It reports false if the
// context has no request ID or the request ID is empty.
func RequestID(ctx context.Context) (string, bool) {
	requestID, _ := ctx.Value(contextKeyRequestID).(string)
	return requestID, requestID != ""
}

// NewRequestID returns a new, unique request ID.
func NewRequestID() string {
	return ulid.Make().String()
}
