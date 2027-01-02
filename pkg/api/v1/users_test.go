package api_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/ulid"
)

// The user types round trip through lani.
func TestUsersLani(t *testing.T) {
	created := time.Date(2027, time.January, 2, 13, 0, 0, 0, time.UTC)
	full := &api.User{ID: ulid.MustParse("01JZ8V0Q1R2S3T4V5W6X7Y8Z90"), Username: "ada", Created: created, Modified: created.Add(time.Hour)}

	requireLaniRoundTrip(t, []laniCase{
		{"User-full", full, func() lani.Decodable { return &api.User{} }},
		{"User-empty", &api.User{}, func() lani.Decodable { return &api.User{} }},
		{"CreateUserRequest-full", &api.CreateUserRequest{Username: "ada", Password: "lovelace analytical engine"}, func() lani.Decodable { return &api.CreateUserRequest{} }},
		{"ChangePasswordRequest-full", &api.ChangePasswordRequest{Password: "difference engine"}, func() lani.Decodable { return &api.ChangePasswordRequest{} }},
		{"ChangePasswordRequest-empty", &api.ChangePasswordRequest{}, func() lani.Decodable { return &api.ChangePasswordRequest{} }},
	})
}

// A reply about a user never has a password or its hash.
func TestUserHasNoPassword(t *testing.T) {
	data, err := json.Marshal(&api.User{ID: ulid.Make(), Username: "ada"})
	require.NoError(t, err, "expected the user to encode")

	var fields map[string]any
	require.NoError(t, json.Unmarshal(data, &fields), "expected the user to decode")
	require.ElementsMatch(t, []string{"id", "username"}, keysOf(fields), "expected only the ID and username of a user without times")
}

func keysOf(m map[string]any) (keys []string) {
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

func TestUserRequestValidate(t *testing.T) {
	tests := []struct {
		name    string
		request interface{ Validate() error }
		fields  int
	}{
		{"CreateValid", &api.CreateUserRequest{Username: "ada", Password: "quiet secret"}, 0},
		{"CreateMissing", &api.CreateUserRequest{}, 2},
		{"CreateInvalid", &api.CreateUserRequest{Username: "a b", Password: "short"}, 2},
		{"ChangeValid", &api.ChangePasswordRequest{Password: "quiet secret"}, 0},
		{"ChangeMissing", &api.ChangePasswordRequest{}, 1},
		{"ChangeInvalid", &api.ChangePasswordRequest{Password: "short"}, 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.request.Validate()
			if tc.fields == 0 {
				require.NoError(t, err, "expected the request to be valid")
				return
			}

			var verrs errors.ValidationErrors
			require.ErrorAs(t, err, &verrs, "expected validation errors")
			require.Len(t, verrs, tc.fields, "expected every invalid field to be reported")
		})
	}
}
