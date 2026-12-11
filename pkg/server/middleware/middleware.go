package middleware

import (
	"net/http"
	"slices"
)

// Middleware wraps an http.Handler with behavior that runs before or after it, or that
// replies to the request without calling it.
type Middleware func(next http.Handler) http.Handler

// Chain wraps h in the middleware so that the first middleware is the outermost: it
// runs first before the handler and last after it. Nil middleware are skipped, so that
// middleware that is disabled by configuration can return nil.
func Chain(h http.Handler, m ...Middleware) http.Handler {
	if len(m) < 1 {
		return h
	}

	// Wrap the handler in the middleware in a reverse loop to preserve order
	wrapped := h
	for _, v := range slices.Backward(m) {
		if v != nil {
			wrapped = v(wrapped)
		}
	}
	return wrapped
}
