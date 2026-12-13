package errors_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
)

type stringer struct{}

func (stringer) String() string { return "from a stringer" }

// Checks that Status takes the message of the reply from each kind of value it accepts.
func TestStatus(t *testing.T) {
	tests := []struct {
		name     string
		err      any
		expected string
	}{
		{"Nil", nil, ""},
		{"Error", errors.New("from an error"), "from an error"},
		{"String", "from a string", "from a string"},
		{"Stringer", stringer{}, "from a stringer"},
		{"Other", 42, "42"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			serr := errors.Status(http.StatusTeapot, tc.err)
			require.Equal(t, http.StatusTeapot, serr.Code, "the status error must keep its code")
			require.Equal(t, tc.expected, serr.Message, "the message must be taken from the value")
		})
	}

	serr := errors.Statusf(http.StatusBadRequest, "bad %s at %d", "value", 3)
	require.Equal(t, "bad value at 3", serr.Message, "Statusf must format the message")
	require.EqualError(t, serr, "[400] bad value at 3", "the error string is the code and the message")
}

// Checks that StatusCode finds the code of a StatusError anywhere in the chain of an
// error, including an IndexError wrapped by another error (a regression: the type
// assertion it replaced returned 500 for any wrapped status error).
func TestStatusCode(t *testing.T) {
	indexErr := errors.Index("email", errors.ErrUniqueConflict, errors.New("duplicate"))

	tests := []struct {
		name     string
		err      error
		expected int
	}{
		{"Nil", nil, http.StatusOK},
		{"StatusError", errors.ErrNoCollection, http.StatusNotFound},
		{"Wrapped", errors.Fmt("could not open: %w", errors.ErrNoCollection), http.StatusNotFound},
		{"IndexError", indexErr, http.StatusConflict},
		{"WrappedIndexError", errors.Fmt("could not store object: %w", indexErr), http.StatusConflict},
		{"Joined", errors.Join(errors.New("other"), errors.ErrInvalidMatch), http.StatusBadRequest},
		{"NotStatus", errors.New("secret internal failure"), http.StatusInternalServerError},
		{"InvalidCode", errors.Status(42, "too low"), http.StatusInternalServerError},
		{"CodeTooHigh", errors.Status(600, "too high"), http.StatusInternalServerError},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, errors.StatusCode(tc.err), "the code must come from the first status error in the chain")
		})
	}
}
