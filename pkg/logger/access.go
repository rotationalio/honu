package logger

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"

	"go.rtnl.ai/honu/pkg/server/response"
	"go.rtnl.ai/honu/pkg/tracing"
)

// Keys of the access log record. The HTTP request attributes are grouped under
// HTTPRequestKey with the field names of the Google Cloud Logging HttpRequest, so that
// Cloud Logging shows the record as a request; they are the same in plain JSON.
// See: https://cloud.google.com/logging/docs/reference/v2/rest/v2/LogEntry#HttpRequest
const (
	HTTPRequestKey  = "httpRequest"
	RequestIDKey    = "request_id"
	RoutePatternKey = "pattern"
	SubjectKey      = "user"
	AbortedKey      = "aborted"

	requestMethodKey = "requestMethod"
	requestURLKey    = "requestUrl"
	statusKey        = "status"
	responseSizeKey  = "responseSize"
	userAgentKey     = "userAgent"
	remoteIPKey      = "remoteIp"
	latencyKey       = "latency"
	protocolKey      = "protocol"
)

// AccessLog is middleware that writes one log record for every request after it is
// served, with the method, URL, status code, response size, latency, protocol, user
// agent, and remote address of the request, its request ID, and the route pattern that
// it matched. The record is JSON unless console logging is enabled.
//
// The status, size, latency, and route pattern are read from the response.Recorder
// installed at the root of the handler chain, which AccessLog installs itself if there
// is none. The request ID is read from the request context, so AccessLog must come after
// the request ID middleware.
//
// A handler sets the level of its record with SetAccessLevel, e.g. so that frequent
// probe requests are only logged at the trace level. Otherwise, server errors (5xx) are
// logged at the error level, client errors (4xx) at the warn level, and every other
// request at the info level. A request whose handler panics, such as with
// http.ErrAbortHandler, is always logged at the error level with aborted set to true.
// The panic is not recovered, so that it reaches net/http with its stack.
func AccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := response.Find(w)
		if rec == nil {
			rec = response.New(w)
			w = rec
		}

		// A context value cannot be passed back up the handler chain, so the handler
		// sets its level in a slot that is added to the context here.
		slot := &accessLevel{}
		r = r.WithContext(context.WithValue(r.Context(), accessLevelKey{}, slot))

		// If next panics, completed is still false when the deferred call runs.
		completed := false
		defer func() { logRequest(r, rec, slot, !completed) }()

		next.ServeHTTP(w, r)
		completed = true
	})
}

// SetAccessLevel sets the level at which the access log records the request with the
// context, instead of the level chosen from its status code. Handlers call it with the
// request context, e.g. logger.SetAccessLevel(r.Context(), logger.LevelTrace). Only
// the last level set is used. It reports false if the request is not served by
// AccessLog, in which case nothing is logged for it.
func SetAccessLevel(ctx context.Context, lvl slog.Level) bool {
	slot, ok := ctx.Value(accessLevelKey{}).(*accessLevel)
	if !ok {
		return false
	}

	slot.Lock()
	defer slot.Unlock()
	slot.level, slot.set = lvl, true
	return true
}

// The context key of the access level slot.
type accessLevelKey struct{}

// The level that a handler set for the access log record of its request. It is locked
// in case the handler sets it from another goroutine, e.g. while streaming.
type accessLevel struct {
	sync.Mutex
	level slog.Level
	set   bool
}

// Returns the level that the handler set, and whether it set one.
func (a *accessLevel) get() (slog.Level, bool) {
	a.Lock()
	defer a.Unlock()
	return a.level, a.set
}

// Writes the access log record of the request from what the recorder recorded.
func logRequest(r *http.Request, rec *response.Recorder, slot *accessLevel, aborted bool) {
	status := rec.Status()

	lvl, set := slot.get()
	switch {
	case aborted:
		lvl = LevelError
	case set:
		// Keep the level that the handler set.
	case status >= http.StatusInternalServerError:
		lvl = LevelError
	case status >= http.StatusBadRequest:
		lvl = LevelWarn
	default:
		lvl = LevelInfo
	}

	attrs := []slog.Attr{
		slog.Group(HTTPRequestKey,
			slog.String(requestMethodKey, r.Method),
			slog.String(requestURLKey, r.URL.RequestURI()),
			slog.Int(statusKey, status),
			slog.String(responseSizeKey, strconv.FormatInt(rec.Written(), 10)),
			slog.String(userAgentKey, r.UserAgent()),
			slog.String(remoteIPKey, r.RemoteAddr),
			slog.String(latencyKey, latency(rec)),
			slog.String(protocolKey, r.Proto),
		),
		slog.String(RoutePatternKey, rec.Pattern()),
	}

	if requestID, ok := tracing.RequestID(r.Context()); ok {
		attrs = append(attrs, slog.String(RequestIDKey, requestID))
	}

	if subject := rec.Subject(); subject != "" {
		attrs = append(attrs, slog.String(SubjectKey, subject))
	}

	if aborted {
		attrs = append(attrs, slog.Bool(AbortedKey, true))
	}

	msg := fmt.Sprintf("%s %s %d", r.Method, r.URL.Path, status)
	Log(r.Context(), lvl, msg, attrs...)
}

// Returns the duration of the request in the format of a Google Cloud Logging latency:
// seconds with nine fractional digits and an "s" suffix, e.g. "0.012345678s".
func latency(rec *response.Recorder) string {
	return strconv.FormatFloat(rec.Duration().Seconds(), 'f', 9, 64) + "s"
}
