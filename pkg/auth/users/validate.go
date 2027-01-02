package users

import (
	"strings"
	"unicode/utf8"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/ulid"
)

// The limits of usernames and passwords. A username is ASCII, so its length in bytes is
// its length in characters. The minimum length of a password is counted in characters,
// and the maximum in bytes, which bounds the work of hashing it.
const (
	MinUsernameLength = 3
	MaxUsernameLength = 64
	MinPasswordLength = 8
	MaxPasswordBytes  = 1024
)

// Validate returns ValidationErrors that report every field that is not valid for a new
// user: the username of the user (see ValidateUsername) and the secret to be set as its
// password (see ValidatePassword). The secret is an argument because the user only holds
// its hash. A stored user is not validated again when it is read or changed, so that a
// change to the rules does not lock out existing users.
func (u *User) Validate(secret string) error {
	var fields []*errors.FieldError
	if u.Username == "" {
		fields = append(fields, errors.MissingField("username"))
	} else if err := ValidateUsername(u.Username); err != nil {
		fields = append(fields, errors.InvalidField("username", err))
	}

	if secret == "" {
		fields = append(fields, errors.MissingField("password"))
	} else if err := ValidatePassword(secret); err != nil {
		fields = append(fields, errors.InvalidField("password", err))
	}
	return errors.ValidationError(nil, fields...)
}

// ValidateUsername returns an error if the username cannot be given to a new user. A
// username is 3 to 64 ASCII letters, digits, and the characters . _ - @, and starts with
// a letter or digit. It cannot be a ULID, so that an identifier is never both the ID of
// one user and the username of another.
func ValidateUsername(username string) error {
	if len(username) < MinUsernameLength || len(username) > MaxUsernameLength {
		return errors.ErrUsernameLength
	}

	if strings.ContainsFunc(username, func(r rune) bool { return !isAlphanumeric(r) && !strings.ContainsRune("._-@", r) }) {
		return errors.ErrUsernameChar
	}

	if !isAlphanumeric(rune(username[0])) {
		return errors.ErrUsernameStart
	}

	// ParseStrict is needed: Parse accepts any string of the length of a ULID.
	if _, err := ulid.ParseStrict(username); err == nil {
		return errors.ErrUsernameULID
	}
	return nil
}

// ValidatePassword returns an error if the secret cannot be set as a password.
func ValidatePassword(secret string) error {
	if utf8.RuneCountInString(secret) < MinPasswordLength || len(secret) > MaxPasswordBytes {
		return errors.ErrPasswordLength
	}
	return nil
}

// Reports whether the rune is an ASCII letter or digit.
func isAlphanumeric(r rune) bool {
	return ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9')
}
