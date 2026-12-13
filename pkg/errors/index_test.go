package errors_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
)

// Checks that an IndexError carries the code of its status error with a reply that
// names the index, and that errors.Is and errors.As find the status error, the cause,
// and the IndexError through other wrapping errors.
func TestIndexError(t *testing.T) {
	cause := errors.New("value does not match the type of the indexed field")
	err := errors.Fmt("could not store object: %w", errors.Index("length", errors.ErrUnindexableDocument, cause))

	var statusErr *api.StatusError
	require.True(t, errors.As(err, &statusErr), "an IndexError must be found as a StatusError")
	require.Equal(t, http.StatusUnprocessableEntity, statusErr.Code, "the code must be taken from the status error")
	require.Equal(t, `index "length": value does not match the type of the indexed field`, statusErr.Reply.Error, "the StatusError found must be the one that names the index")
	require.Equal(t, api.ErrorStatus(statusErr), http.StatusUnprocessableEntity, "the found StatusError must report its code")

	require.ErrorIs(t, err, errors.ErrUnindexableDocument, "errors.Is must report the status error the IndexError was created with")
	require.ErrorIs(t, err, cause, "errors.Is must report the cause")
	require.NotErrorIs(t, err, errors.ErrUniqueConflict, "errors.Is must not report other status errors")

	var indexErr *errors.IndexError
	require.True(t, errors.As(err, &indexErr), "errors.As must find the IndexError")
	require.Equal(t, "length", indexErr.Index, "the IndexError must name the index")
	require.Equal(t, cause, indexErr.Err, "the IndexError must hold the cause")
	require.EqualError(t, indexErr, `[422] index "length": value does not match the type of the indexed field`, "the message is the status code and the reply")
}
