package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
)

func TestRestoreRequestLani(t *testing.T) {
	restore := func() lani.Decodable { return &api.RestoreRequest{} }
	requireLaniRoundTrip(t, []laniCase{
		{"Empty", &api.RestoreRequest{}, restore},
		{"Version", &api.RestoreRequest{Version: "8.12"}, restore},
	})
}

// Checks that a restore request requires a version in the PID.VID format.
func TestRestoreRequestValidate(t *testing.T) {
	tests := []struct {
		name    string
		version string
		err     string
	}{
		{"valid", "8.12", ""},
		{"missing", "", "missing version: this field is required"},
		{"no VID", "8", "invalid field version: version must be formatted as PID.VID such as 8.12"},
		{"not a number", "eight.twelve", "invalid field version: version must be formatted as PID.VID such as 8.12"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := (&api.RestoreRequest{Version: tc.version}).Validate()
			if tc.err == "" {
				require.NoError(t, err, "a version in the PID.VID format is valid")
				return
			}

			require.EqualError(t, err, tc.err, "the error must name the version field and the issue")

			var verrs errors.ValidationErrors
			require.True(t, errors.As(err, &verrs), "the error must be validation errors so that it is sent with field details")
		})
	}
}
