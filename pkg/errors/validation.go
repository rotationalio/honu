package errors

import (
	"fmt"
	"net/http"
	"strings"
)

// MissingField reports a required field that was not set.
func MissingField(field string) *FieldError {
	return &FieldError{verb: "missing", Field: field, Issue: "this field is required"}
}

// IncorrectField reports a field whose value is not valid, with the issue describing
// what is wrong with it.
func IncorrectField(field, issue string) *FieldError {
	return &FieldError{verb: "invalid field", Field: field, Issue: issue}
}

// InvalidField reports a field whose value was rejected with err, such as a status
// error like ErrEmptyName. The issue is the message of err without the status code,
// and errors.Is reports err through the field error and the ValidationErrors that hold
// it.
func InvalidField(field string, err error) *FieldError {
	issue := err.Error()
	var serr *StatusError
	if As(err, &serr) {
		issue = strings.Replace(issue, serr.Error(), serr.Message, 1)
	}
	return &FieldError{verb: "invalid field", Field: field, Issue: issue, err: err}
}

// ReadOnlyField reports a field that was set but cannot be written by the user.
func ReadOnlyField(field string) *FieldError {
	return &FieldError{verb: "read-only field", Field: field, Issue: "this field cannot be written by the user"}
}

// OneOfMissing reports that none of the fields was set when one of them is required.
// It panics if no fields are given.
func OneOfMissing(fields ...string) *FieldError {
	switch len(fields) {
	case 0:
		panic("no fields specified for one of")
	case 1:
		return MissingField(fields[0])
	default:
		return &FieldError{verb: "missing one of", Field: fieldList(fields...), Issue: "at most one of these fields is required"}
	}
}

// OneOfTooMany reports that more than one of the fields was set when at most one may
// be. It panics if fewer than two fields are given.
func OneOfTooMany(fields ...string) *FieldError {
	if len(fields) < 2 {
		panic("must specify at least two fields for one of too many")
	}
	return &FieldError{verb: "specify only one of", Field: fieldList(fields...), Issue: "at most one of these fields may be specified"}
}

// ValidationError collects the field errors into ValidationErrors, skipping nil field
// errors. If err is already ValidationErrors, the field errors are appended to it; any
// other non-nil err is added as an invalid input. It returns nil if there are no field
// errors, so that it can be returned directly from a Validate method.
func ValidationError(err error, errs ...*FieldError) error {
	var verr ValidationErrors
	if err == nil {
		verr = make(ValidationErrors, 0, len(errs))
	} else {
		var ok bool
		if verr, ok = err.(ValidationErrors); !ok {
			verr = make(ValidationErrors, 0, len(errs)+1)
			verr = append(verr, &FieldError{verb: "invalid", Field: "input", Issue: err.Error()})
		}
	}

	for _, e := range errs {
		if e != nil {
			verr = append(verr, e)
		}
	}

	if len(verr) == 0 {
		return nil
	}
	return verr
}

//===========================================================================
// Field Errors
//===========================================================================

// FieldError describes what is wrong with one field of a request. The field is the
// name the client used, such as a JSON field or a query parameter, with a dotted path
// for a nested field.
type FieldError struct {
	Field string // the name of the field, such as "person.last_name"
	Issue string // what is wrong with the field, such as "this field is required"
	verb  string // a summary of the problem that leads the error message
	err   error  // the error the field was rejected with, if any
}

// Error returns the summary, the field, and the issue, such as
// "missing name: this field is required". A field error decoded by the client has no
// summary, so its message is the field and the issue.
func (e *FieldError) Error() string {
	if e.verb == "" {
		return fmt.Sprintf("%s: %s", e.Field, e.Issue)
	}
	return fmt.Sprintf("%s %s: %s", e.verb, e.Field, e.Issue)
}

// Unwrap returns the error the field was rejected with, or nil.
func (e *FieldError) Unwrap() error {
	return e.err
}

// Subfield prefixes the field with the name of its parent, and returns the field error.
func (e *FieldError) Subfield(parent string) *FieldError {
	e.Field = fmt.Sprintf("%s.%s", parent, e.Field)
	return e
}

// SubfieldArray prefixes the field with the name of its parent array and its index in
// the array, and returns the field error. If the field is empty, because the element of
// the array is itself the value that is wrong, the field is only the parent and the
// index, such as "addresses[1]".
func (e *FieldError) SubfieldArray(parent string, index int) *FieldError {
	if e.Field == "" {
		e.Field = fmt.Sprintf("%s[%d]", parent, index)
		return e
	}
	e.Field = fmt.Sprintf("%s[%d].%s", parent, index, e.Field)
	return e
}

//===========================================================================
// Validation Errors
//===========================================================================

// ValidationErrors lists every field of a request that is not valid. errors.As finds
// it as a 400 StatusError that carries the field errors, so that the client receives
// one reply that lists all of them.
type ValidationErrors []*FieldError

// Error returns the field error if there is only one, otherwise the number of field
// errors followed by each of them on its own line.
func (e ValidationErrors) Error() string {
	if len(e) == 1 {
		return e[0].Error()
	}

	errs := make([]string, 0, len(e))
	for _, err := range e {
		errs = append(errs, err.Error())
	}

	return fmt.Sprintf("%d validation errors occurred:\n  %s", len(e), strings.Join(errs, "\n  "))
}

// Status returns the 400 StatusError that is sent to the client for the validation
// errors. Its message is the field error if there is only one, otherwise the number
// of field errors, which are listed in the reply's details.
func (e ValidationErrors) Status() *StatusError {
	serr := &StatusError{Code: http.StatusBadRequest, Fields: e}
	if len(e) == 1 {
		serr.Message = e[0].Error()
	} else {
		serr.Message = fmt.Sprintf("%d validation errors occurred", len(e))
	}
	return serr
}

// As sets a **StatusError target to the status of the validation errors, so that the
// server renders them as a 400 reply that lists the fields.
func (e ValidationErrors) As(target any) bool {
	if serr, ok := target.(**StatusError); ok {
		*serr = e.Status()
		return true
	}
	return false
}

// Unwrap returns the field errors, so that errors.Is reports the errors that the
// fields were rejected with. errors.As finds the StatusError of the validation errors
// (see As) before any status error of a field.
func (e ValidationErrors) Unwrap() []error {
	errs := make([]error, 0, len(e))
	for _, field := range e {
		errs = append(errs, field)
	}
	return errs
}

// Returns the fields joined with commas and "or", such as "foo, bar, or baz".
func fieldList(fields ...string) string {
	switch len(fields) {
	case 0:
		return ""
	case 1:
		return fields[0]
	case 2:
		return fmt.Sprintf("%s or %s", fields[0], fields[1])
	default:
		last := len(fields) - 1
		return fmt.Sprintf("%s, or %s", strings.Join(fields[0:last], ", "), fields[last])
	}
}
