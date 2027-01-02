package users_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/auth/users"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/ulid"
)

func TestValidateUsername(t *testing.T) {
	tests := []struct {
		name     string
		username string
		err      error
	}{
		{"Simple", "ada", nil},
		{"EveryCharacter", "Ada.Lovelace_1-b@example.com", nil},
		{"StartsWithDigit", "1ada", nil},
		{"Longest", strings.Repeat("a", users.MaxUsernameLength), nil},
		{"NotULIDOfSameLength", strings.Repeat("u", 26), nil},
		{"Empty", "", errors.ErrUsernameLength},
		{"TooShort", "ad", errors.ErrUsernameLength},
		{"TooLong", strings.Repeat("a", users.MaxUsernameLength+1), errors.ErrUsernameLength},
		{"Space", "ada lovelace", errors.ErrUsernameChar},
		{"Colon", "ada:1", errors.ErrUsernameChar},
		{"Slash", "ada/1", errors.ErrUsernameChar},
		{"NotASCII", "adá", errors.ErrUsernameChar},
		{"StartsWithPunctuation", ".ada", errors.ErrUsernameStart},
		{"ULID", ulid.Make().String(), errors.ErrUsernameULID},
		{"LowercaseULID", strings.ToLower(ulid.Make().String()), errors.ErrUsernameULID},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := users.ValidateUsername(tc.username)
			if tc.err == nil {
				require.NoError(t, err, "expected the username %q to be valid", tc.username)
				return
			}
			require.ErrorIs(t, err, tc.err, "expected the username %q to be rejected for its reason", tc.username)
		})
	}
}

func TestValidatePassword(t *testing.T) {
	tests := []struct {
		name   string
		secret string
		valid  bool
	}{
		{"Shortest", "12345678", true},
		{"ShortestInCharacters", strings.Repeat("é", users.MinPasswordLength), true},
		{"Longest", strings.Repeat("a", users.MaxPasswordBytes), true},
		{"Empty", "", false},
		{"TooShort", "1234567", false},
		{"TooFewCharacters", strings.Repeat("é", users.MinPasswordLength-1), false},
		{"TooManyBytes", strings.Repeat("é", users.MaxPasswordBytes/2+1), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := users.ValidatePassword(tc.secret)
			if tc.valid {
				require.NoError(t, err, "expected the password to be valid")
				return
			}
			require.ErrorIs(t, err, errors.ErrPasswordLength, "expected the password to be rejected for its length")
		})
	}
}

func TestUserValidate(t *testing.T) {
	tests := []struct {
		name     string
		username string
		secret   string
		errs     []error // the reasons that are reported, one for each invalid field
		fields   int
	}{
		{"Valid", "ada", "quiet secret", nil, 0},
		{"Missing", "", "", nil, 2},
		{"InvalidUsername", "a b", "quiet secret", []error{errors.ErrUsernameChar}, 1},
		{"InvalidPassword", "ada", "short", []error{errors.ErrPasswordLength}, 1},
		{"BothInvalid", "a b", "short", []error{errors.ErrUsernameChar, errors.ErrPasswordLength}, 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := (&users.User{Username: tc.username}).Validate(tc.secret)
			if tc.fields == 0 {
				require.NoError(t, err, "expected the user to be valid")
				return
			}

			var verrs errors.ValidationErrors
			require.ErrorAs(t, err, &verrs, "expected validation errors")
			require.Len(t, verrs, tc.fields, "expected every invalid field to be reported")
			for _, reason := range tc.errs {
				require.ErrorIs(t, err, reason, "expected the reason that the field is invalid")
			}
		})
	}
}

// New does not return a user that is not valid.
func TestNewInvalid(t *testing.T) {
	user, err := users.New(context.Background(), ulid.Make(), "ada", "short", nil)
	require.ErrorIs(t, err, errors.ErrPasswordLength, "expected a short password to be rejected")
	require.Nil(t, user, "expected no user to be returned")
}
