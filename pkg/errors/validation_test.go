package errors_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
)

func TestValidationErrors(t *testing.T) {

	t.Run("Nil", func(t *testing.T) {
		require.NoError(t, errors.ValidationError(nil, nil, nil, nil, nil), "no field errors must return nil")
	})

	t.Run("Single", func(t *testing.T) {
		testCases := []struct {
			err      error
			errs     []*errors.FieldError
			expected string
		}{
			{
				nil,
				[]*errors.FieldError{errors.MissingField("foo")},
				"missing foo: this field is required",
			},
			{
				make(errors.ValidationErrors, 0),
				[]*errors.FieldError{errors.MissingField("foo")},
				"missing foo: this field is required",
			},
			{
				nil,
				[]*errors.FieldError{nil, errors.MissingField("foo"), nil},
				"missing foo: this field is required",
			},
		}

		for i, tc := range testCases {
			err := errors.ValidationError(tc.err, tc.errs...)
			require.EqualError(t, err, tc.expected, "test case %d failed", i)
		}
	})

	t.Run("Multi", func(t *testing.T) {
		testCases := []struct {
			err      error
			errs     []*errors.FieldError
			expected string
		}{
			{
				nil,
				[]*errors.FieldError{errors.MissingField("foo"), errors.MissingField("bar")},
				"2 validation errors occurred:\n  missing foo: this field is required\n  missing bar: this field is required",
			},
			{
				nil,
				[]*errors.FieldError{nil, errors.MissingField("foo"), nil, errors.MissingField("bar"), nil},
				"2 validation errors occurred:\n  missing foo: this field is required\n  missing bar: this field is required",
			},
			{
				errors.ValidationErrors([]*errors.FieldError{errors.MissingField("foo")}),
				[]*errors.FieldError{nil, errors.MissingField("bar"), nil},
				"2 validation errors occurred:\n  missing foo: this field is required\n  missing bar: this field is required",
			},
		}

		for i, tc := range testCases {
			err := errors.ValidationError(tc.err, tc.errs...)
			require.EqualError(t, err, tc.expected, "test case %d failed", i)
		}
	})

	t.Run("OneOfMissing", func(t *testing.T) {
		testCases := []struct {
			fields   []string
			expected string
		}{
			{
				[]string{"foo"},
				"missing foo: this field is required",
			},
			{
				[]string{"foo", "bar"},
				"missing one of foo or bar: at most one of these fields is required",
			},
			{
				[]string{"foo", "bar", "zap"},
				"missing one of foo, bar, or zap: at most one of these fields is required",
			},
			{
				[]string{"foo", "bar", "zap", "baz"},
				"missing one of foo, bar, zap, or baz: at most one of these fields is required",
			},
		}

		for i, tc := range testCases {
			err := errors.OneOfMissing(tc.fields...)
			require.EqualError(t, err, tc.expected, "test case %d failed", i)
		}
	})

	t.Run("OneOfTooMany", func(t *testing.T) {
		testCases := []struct {
			fields   []string
			expected string
		}{
			{
				[]string{"foo", "bar"},
				"specify only one of foo or bar: at most one of these fields may be specified",
			},
			{
				[]string{"foo", "bar", "zap"},
				"specify only one of foo, bar, or zap: at most one of these fields may be specified",
			},
			{
				[]string{"foo", "bar", "zap", "baz"},
				"specify only one of foo, bar, zap, or baz: at most one of these fields may be specified",
			},
		}

		for i, tc := range testCases {
			err := errors.OneOfTooMany(tc.fields...)
			require.EqualError(t, err, tc.expected, "test case %d failed", i)
		}
	})
}

func ExampleValidationErrors() {
	err := errors.ValidationError(
		nil,
		errors.MissingField("name"),
		errors.IncorrectField("ssn", "ssn should be 8 digits only"),
		nil,
		errors.MissingField("date_of_birth"),
		nil,
	)

	fmt.Println(err)
	// Output:
	// 	3 validation errors occurred:
	//   missing name: this field is required
	//   invalid field ssn: ssn should be 8 digits only
	//   missing date_of_birth: this field is required
}

func TestFieldError(t *testing.T) {
	t.Run("Subfield", func(t *testing.T) {
		tests := []struct {
			err      *errors.FieldError
			parent   string
			expected string
		}{
			{
				errors.MissingField("last_name"),
				"person",
				"missing person.last_name: this field is required",
			},
			{
				errors.IncorrectField("banner", "banner must have ## prefix"),
				"prom.queen",
				"invalid field prom.queen.banner: banner must have ## prefix",
			},
		}

		for i, tc := range tests {
			err := tc.err.Subfield(tc.parent)
			require.EqualError(t, err, tc.expected, "test case %d failed", i)
		}
	})

	t.Run("SubfieldArray", func(t *testing.T) {
		tests := []struct {
			err      *errors.FieldError
			parent   string
			index    int
			expected string
		}{
			{
				errors.MissingField("last_name"),
				"persons",
				0,
				"missing persons[0].last_name: this field is required",
			},
			{
				errors.IncorrectField("banner", "banner must have ## prefix"),
				"prom.queens",
				14,
				"invalid field prom.queens[14].banner: banner must have ## prefix",
			},
			{
				errors.IncorrectField("", "not an address"),
				"addresses",
				1,
				"invalid field addresses[1]: not an address",
			},
		}

		for i, tc := range tests {
			err := tc.err.SubfieldArray(tc.parent, tc.index)
			require.EqualError(t, err, tc.expected, "test case %d failed", i)
		}
	})
}

// Checks that errors.As finds validation errors as a 400 StatusError that carries the
// field errors, including through wrapping, and that the message is the field error
// when there is one and the number of field errors when there are more.
func TestValidationErrorsStatus(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		message string
		fields  int
	}{
		{"One", errors.ValidationError(nil, errors.MissingField("name")), "missing name: this field is required", 1},
		{"Many", errors.ValidationError(nil, errors.MissingField("name"), errors.ReadOnlyField("id")), "2 validation errors occurred", 2},
		{"Wrapped", errors.Fmt("could not create collection: %w", errors.ValidationError(nil, errors.MissingField("name"))), "missing name: this field is required", 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var serr *errors.StatusError
			require.True(t, errors.As(tc.err, &serr), "validation errors must be found as a StatusError so that they are rendered")
			require.Equal(t, http.StatusBadRequest, serr.Code, "validation errors are a bad request")
			require.Equal(t, tc.message, serr.Message, "the message summarizes the field errors")
			require.Len(t, serr.Fields, tc.fields, "the status error must carry every field error for the reply's details")
			require.Equal(t, http.StatusBadRequest, errors.StatusCode(tc.err), "StatusCode must find the code of validation errors")

			var verrs errors.ValidationErrors
			require.True(t, errors.As(tc.err, &verrs), "errors.As must still find the validation errors themselves")
		})
	}

	var notStatus *errors.IndexError
	require.False(t, errors.ValidationErrors{errors.MissingField("name")}.As(&notStatus), "validation errors are only found as a StatusError")
}

// Checks the message of a field error decoded by the client, which has no summary.
func TestFieldErrorWithoutVerb(t *testing.T) {
	err := &errors.FieldError{Field: "value or prefix", Issue: "at most one of these fields may be specified"}
	require.EqualError(t, err, "value or prefix: at most one of these fields may be specified", "a decoded field error is the field and the issue")
}

// Checks that an invalid field's issue is the message of its error without the status
// code, and that errors.Is reports the error through the field and the validation
// errors.
func TestInvalidField(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		issue string
	}{
		{"StatusError", errors.ErrEmptyName, "identifier names cannot be empty"},
		{"WrappedStatusError", errors.Fmt("%w: invalid character ' ' at position 3", errors.ErrNameChar), "identifier names cannot contain spaces or punctuation: invalid character ' ' at position 3"},
		{"PlainError", errors.New("not a turtle"), "not a turtle"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			field := errors.InvalidField("name", tc.err)
			require.Equal(t, "name", field.Field, "the field error must name the field")
			require.Equal(t, tc.issue, field.Issue, "the issue must be the message of the error without the status code")
			require.EqualError(t, field, "invalid field name: "+tc.issue, "the message must summarize the field and the issue")
			require.ErrorIs(t, field, tc.err, "errors.Is must report the error through the field error")

			verrs := errors.ValidationError(nil, errors.MissingField("id"), field)
			require.ErrorIs(t, verrs, tc.err, "errors.Is must report the error through the validation errors")
			require.Equal(t, http.StatusBadRequest, errors.StatusCode(verrs), "the validation errors must be a 400 rather than the code of a field's error")
		})
	}
}
