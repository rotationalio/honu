package handler

import (
	"log/slog"
	"net/http"
	"runtime/debug"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/server/response"
	"go.rtnl.ai/honu/pkg/tracing"
)

// Func is an HTTP handler that returns an error instead of writing it to the response.
// Its ServeHTTP method renders the error, recovers panics, and logs errors that occur
// after the response has started.
//
// Func returns error rather than *api.StatusError so that a nil *api.StatusError is
// never returned as a non-nil error interface.
type Func func(w http.ResponseWriter, r *http.Request) error

// ServeHTTP calls f and handles the error that it returns or the panic that it raises:
//
//   - A status error is rendered with its code in the negotiated content type.
//   - Any other error is logged in full and the client receives a generic 500 reply.
//   - A panic is logged with its stack and the client receives a generic 500 reply.
//     http.ErrAbortHandler is re-raised so that net/http aborts the response.
//   - If the response has already started, the error or panic is only logged, because
//     the status code has already been sent.
//
// ServeHTTP uses the response.Recorder installed at the root of the handler chain to
// tell whether the response has started, or installs one if there is none.
func (f Func) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := response.Find(w)
	if rec == nil {
		rec = response.New(w)
		w = rec
	}

	defer func() {
		if v := recover(); v != nil {
			if v == http.ErrAbortHandler {
				panic(v)
			}

			logger.Error("recovered from panic in handler", requestAttrs(r,
				slog.Any("panic", v),
				slog.String("stack", string(debug.Stack())),
				slog.Bool("response_started", rec.Started()),
			)...)

			if !rec.Started() {
				render.Error(w, r, errors.ErrInternal)
			}
		}
	}()

	// TODO: add telemetry here before the handler is called.

	err := f(w, r)
	if err == nil {
		return
	}

	// NOTE: any code after this point is error handling code only; successful responses
	// (e.g. handler.Func did not return an error) are already finished.

	// The status has already been sent, so the error can only be logged.
	if rec.Started() {
		logger.Error("handler error after response started", requestAttrs(r, logger.Err(err))...)
		return
	}

	// Log any error that is not a status error and send a generic reply instead, so
	// that internal details are never sent to the client.
	var statusError *api.StatusError
	if !errors.As(err, &statusError) {
		logger.Error("internal server error", requestAttrs(r, logger.Err(err))...)
		err = errors.ErrInternal
	}

	render.Error(w, r, err)
}

// Returns the attributes that identify the request in a log message. The request ID
// links the message to the access log line of the request.
func requestAttrs(r *http.Request, attrs ...slog.Attr) []slog.Attr {
	identity := []slog.Attr{
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.String("pattern", r.Pattern),
	}

	if requestID, ok := tracing.RequestID(r.Context()); ok {
		identity = append(identity, slog.String("request_id", requestID))
	}
	return append(identity, attrs...)
}
