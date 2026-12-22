package password

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A hash of "correct horse battery" with the salt "0123456789abcdef" and DefaultParams,
// pinned so that the PHC format and the argon2id output do not change unnoticed.
const vector = "$argon2id$v=19$m=65536,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$UiBIPUuhY3xdXfQ7N3p/au05phWWk9ACmj5PdtUGaas"

func TestHash(t *testing.T) {
	t.Run("Format", func(t *testing.T) {
		phc, err := Hash("hunter2")
		require.NoError(t, err, "expected a password to hash with the default parameters")
		require.True(t, strings.HasPrefix(phc, "$argon2id$v=19$m=65536,t=3,p=4$"), "expected the hash to be a PHC string with the default parameters, got %q", phc)
		require.NotContains(t, phc, "hunter2", "expected the plaintext password not to appear in the hash")
	})

	t.Run("RandomSalt", func(t *testing.T) {
		a, err := Hash("hunter2")
		require.NoError(t, err, "expected the first hash to succeed")
		b, err := Hash("hunter2")
		require.NoError(t, err, "expected the second hash to succeed")
		require.NotEqual(t, a, b, "expected two hashes of the same password to differ because each uses a new salt")
	})

	t.Run("FixedVector", func(t *testing.T) {
		phc, err := hash("correct horse battery", DefaultParams, []byte("0123456789abcdef"))
		require.NoError(t, err, "expected the fixed-salt hash to succeed")
		require.Equal(t, vector, phc, "expected the hash to match the pinned vector")
	})
}

func TestVerify(t *testing.T) {
	testCases := []struct {
		name     string
		password string
		phc      string
		expected bool
	}{
		{"Match", "correct horse battery", vector, true},
		{"WrongPassword", "correct horse", vector, false},
		{"CaseSensitive", "Correct horse battery", vector, false},
		{"EmptyPassword", "", vector, false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := Verify(tc.password, tc.phc)
			require.NoError(t, err, "expected a well-formed hash to verify without an error")
			require.Equal(t, tc.expected, ok, "expected the password match to be %t", tc.expected)
		})
	}

	t.Run("RoundTrip", func(t *testing.T) {
		phc, err := Hash("hunter2")
		require.NoError(t, err, "expected the password to hash")
		ok, err := Verify("hunter2", phc)
		require.NoError(t, err, "expected the new hash to verify without an error")
		require.True(t, ok, "expected the password to match its own hash")
	})

	t.Run("OtherParameters", func(t *testing.T) {
		// A hash made with different cost parameters verifies with the parameters it
		// records, so the defaults can be raised later without breaking old hashes.
		params := Params{Memory: 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 16}
		phc, err := hash("hunter2", params, nil)
		require.NoError(t, err, "expected a hash with custom parameters to be created")

		ok, err := Verify("hunter2", phc)
		require.NoError(t, err, "expected the custom-parameter hash to verify without an error")
		require.True(t, ok, "expected the password to match a hash made with other parameters")
	})
}

func TestVerifyMalformed(t *testing.T) {
	testCases := []struct {
		name string
		phc  string
		err  error
	}{
		{"Empty", "", ErrInvalidHash},
		{"PlaintextPassword", "hunter2", ErrInvalidHash},
		{"WrongAlgorithm", strings.Replace(vector, "argon2id", "argon2i", 1), ErrInvalidHash},
		{"TooFewParts", "$argon2id$v=19$m=65536,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg", ErrInvalidHash},
		{"NoLeadingSeparator", strings.TrimPrefix(vector, "$"), ErrInvalidHash},
		{"BadVersion", strings.Replace(vector, "v=19", "v=x", 1), ErrInvalidHash},
		{"OldVersion", strings.Replace(vector, "v=19", "v=16", 1), ErrHashVersion},
		{"BadParams", strings.Replace(vector, "m=65536,t=3,p=4", "m=65536;t=3", 1), ErrInvalidHash},
		{"ZeroMemory", strings.Replace(vector, "m=65536", "m=0", 1), ErrHashParams},
		{"ZeroIterations", strings.Replace(vector, "t=3", "t=0", 1), ErrHashParams},
		{"ZeroParallelism", strings.Replace(vector, "p=4", "p=0", 1), ErrHashParams},
		{"BadSalt", strings.Replace(vector, "MDEyMzQ1Njc4OWFiY2RlZg", "!!!!", 1), ErrInvalidHash},
		{"BadKey", strings.Replace(vector, "UiBIPUuhY3xdXfQ7N3p/au05phWWk9ACmj5PdtUGaas", "!!!!", 1), ErrInvalidHash},
		{"EmptyKey", vector[:strings.LastIndex(vector, "$")+1], ErrInvalidHash},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := Verify("correct horse battery", tc.phc)
			require.ErrorIs(t, err, tc.err, "expected a malformed hash to be reported, not treated as a wrong password")
			require.False(t, ok, "expected a malformed hash never to match")
		})
	}
}
