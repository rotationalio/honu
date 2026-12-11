package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/lani"
)

// A lani round trip test case: the value to encode and a constructor for the empty
// value that it decodes into.
type laniCase struct {
	name string
	in   lani.Encodable
	out  func() lani.Decodable
}

// Requires that each value round trips through lani without loss and that no
// truncation of its frame decodes. lani.Marshal returns an error if a value does not
// encode exactly Size() bytes, so a round trip checks Size as well as Encode and
// Decode.
func requireLaniRoundTrip(t *testing.T, tests []laniCase) {
	t.Helper()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := lani.Marshal(tc.in)
			require.NoError(t, err, "expected the value to encode exactly Size() bytes")

			out := tc.out()
			require.NoError(t, lani.Unmarshal(data, out), "expected the value to decode")
			require.Equal(t, tc.in, out, "expected the value to round trip without loss")

			// Every truncation of the frame must fail to decode rather than decode a
			// partial value.
			for i := range len(data) - 1 {
				require.Error(t, lani.Unmarshal(data[:i+1], tc.out()), "expected a frame truncated to %d bytes not to decode", i+1)
			}
		})
	}
}
