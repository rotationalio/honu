package errors

import (
	"fmt"

	"go.rtnl.ai/honu/pkg/api/v1"
)

// IndexError reports a write or a lookup that one of a collection's indexes rejected.
// It embeds a StatusError with the code of a status error such as ErrUniqueConflict
// and a reply that names the index and the cause, so that the client is told which
// index rejected the request:
//
//	index "email": another object already has the value of the unique index
//
// errors.As finds the embedded StatusError before any other, so the reply sent to the
// client is the one that names the index. errors.Is reports both the status error the
// IndexError was created with and the cause.
type IndexError struct {
	api.StatusError
	Index  string           // the name of the index
	Err    error            // the cause of the error, such as index.ErrUniqueViolation
	status *api.StatusError // the status error that the code is taken from (for error.Is checking)
}

// Index returns an IndexError for the named index with the code of the status error
// and a reply that names the index and the cause.
func Index(name string, status *api.StatusError, err error) *IndexError {
	return &IndexError{
		StatusError: api.StatusError{
			Code:  status.Code,
			Reply: api.Error(fmt.Sprintf("index %q: %s", name, err)),
		},
		Index:  name,
		Err:    err,
		status: status,
	}
}

// Unwrap returns the embedded StatusError first, so that errors.As finds it before the
// status error the IndexError was created with, followed by that status error and the
// cause.
func (e *IndexError) Unwrap() []error {
	return []error{&e.StatusError, e.status, e.Err}
}
