package options_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/store/options"
)

// Checks that a match may set at most one of a value, a prefix, and a range, with
// either bound setting the range, and that the error names the fields that are set.
func TestMatchValidate(t *testing.T) {
	tests := []struct {
		name  string
		match options.Match
		err   string
	}{
		{"none", options.Match{}, ""},
		{"value", options.Match{Value: "US"}, ""},
		{"prefix", options.Match{Prefix: "U"}, ""},
		{"start", options.Match{Start: int64(1)}, ""},
		{"end", options.Match{End: int64(2)}, ""},
		{"range", options.Match{Start: int64(1), End: int64(2)}, ""},
		{"value and prefix", options.Match{Value: "US", Prefix: "U"}, "specify only one of value or prefix: at most one of these fields may be specified"},
		{"value and end", options.Match{Value: "US", End: "V"}, "specify only one of value or end: at most one of these fields may be specified"},
		{"prefix and range", options.Match{Prefix: "U", Start: "A", End: "V"}, "specify only one of prefix or start: at most one of these fields may be specified"},
		{"all", options.Match{Value: "US", Prefix: "U", Start: "A"}, "specify only one of value, prefix, or start: at most one of these fields may be specified"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.match.Validate()
			if tc.err == "" {
				require.NoError(t, err, "a match with at most one kind set is valid")
				return
			}

			require.EqualError(t, err, tc.err, "the error must name the fields that are set")

			var validationErrs api.ValidationErrors
			require.True(t, errors.As(err, &validationErrs), "the error must be a validation error so that it can be sent with field details")
			require.Len(t, validationErrs, 1, "conflicting kinds are reported as one field error")
		})
	}
}
