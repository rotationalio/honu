package errors

import (
	"fmt"
	"net/http"
)

// StatusError is an error with the HTTP status code and the message to reply with. The
// server renders it as an api.Reply with the code, and the client returns it for a
// reply whose status is not 2xx. Fields lists the fields of the request that are not
// valid, which are sent in the reply's error details.
type StatusError struct {
	Code    int              // the HTTP status code of the reply
	Message string           // the error message of the reply
	Fields  ValidationErrors // the invalid fields of the request, if any
}

// Status returns a StatusError with the code and a message taken from err, which may be
// an error, a string, or a fmt.Stringer.
func Status(code int, err any) *StatusError {
	return &StatusError{Code: code, Message: message(err)}
}

// cSpell:ignore Statusf

// Statusf returns a StatusError with the code and a formatted message.
func Statusf(code int, format string, args ...any) *StatusError {
	return &StatusError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Error returns the status code and the message, such as "[404] collection not found".
func (e *StatusError) Error() string {
	return fmt.Sprintf("[%d] %s", e.Code, e.Message)
}

// StatusCode returns the HTTP status code of the first StatusError in the chain of err:
// 200 if err is nil, and 500 if err has no StatusError or its code is not a valid HTTP
// status code.
func StatusCode(err error) int {
	if err == nil {
		return http.StatusOK
	}

	var serr *StatusError
	if !As(err, &serr) || serr.Code < 100 || serr.Code >= 600 {
		return http.StatusInternalServerError
	}
	return serr.Code
}

// Returns the message of a value passed to Status.
func message(err any) string {
	switch err := err.(type) {
	case nil:
		return ""
	case error:
		return err.Error()
	case string:
		return err
	case fmt.Stringer:
		return err.String()
	default:
		return fmt.Sprintf("%v", err)
	}
}
