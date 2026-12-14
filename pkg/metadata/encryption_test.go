package metadata_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/metadata"
)

func TestEncryption(t *testing.T) {
	// Compute the static size of the Encryption struct
	var staticSize int
	staticSize += 1 // Length of PublicKeyID
	staticSize += 1 // Length of EncryptionKey
	staticSize += 1 // Length of HMACSecret
	staticSize += 1 // Length of Signature
	staticSize += 3 // SealingAlgorithm, EncryptionAlgorithm, SignatureAlgorithm (all uint8)

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "Encryption",
		Fixture:     "encryption.json",
		StaticSize:  staticSize,
		FixtureSize: 161,
		New:         func() TestObject { return &metadata.Encryption{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}

func TestEncryptionAlgorithm(t *testing.T) {
	testCase := &TestEnumCase{
		Name: "EncryptionAlgorithm",
		Values: []TestEnum{
			metadata.Plaintext,
			metadata.AES256_GCM,
			metadata.AES192_GCM,
			metadata.AES128_GCM,
			metadata.HMAC_SHA256,
			metadata.RSA_OAEP_SHA512,
		},
		Strings: []string{
			"PLAINTEXT",
			"AES256_GCM",
			"AES192_GCM",
			"AES128_GCM",
			"HMAC_SHA256",
			"RSA_OAEP_SHA512",
		},
		Unknowns: "UNKNOWN",
		ICase:    true,
		ISpace:   true,
		Parse:    func(s string) (TestEnum, error) { return metadata.ParseEncryptionAlgorithm(s) },
		New:      func(i uint8) Serializable { val := metadata.EncryptionAlgorithm(i); return &val },
	}

	t.Run("String", testCase.TestString)
	t.Run("StringBounds", testCase.TestStringBounds)
	t.Run("Parse", testCase.TestParse)
	t.Run("JSON", testCase.TestJSON)
}

// Every encryption algorithm round trips through JSON as its name, in each of the three
// algorithm fields of Encryption. Regression: the JSON decoding of EncryptionAlgorithm
// called the compression parser, so a valid algorithm was rejected (sc-42114).
func TestEncryptionJSON(t *testing.T) {
	algorithms := []metadata.EncryptionAlgorithm{
		metadata.Plaintext, metadata.AES256_GCM, metadata.AES192_GCM,
		metadata.AES128_GCM, metadata.HMAC_SHA256, metadata.RSA_OAEP_SHA512,
	}

	for _, alg := range algorithms {
		t.Run(alg.String(), func(t *testing.T) {
			in := &metadata.Encryption{SealingAlgorithm: alg, EncryptionAlgorithm: alg, SignatureAlgorithm: alg}
			data, err := json.Marshal(in)
			require.NoError(t, err, "the encryption must encode as JSON")

			out := &metadata.Encryption{}
			require.NoError(t, json.Unmarshal(data, out), "the encryption must decode from its JSON")
			require.Equal(t, in, out, "every algorithm must round trip through JSON")
		})
	}

	// The algorithms of the request in sc-42114, written by a client rather than Go.
	out := &metadata.Encryption{}
	err := json.Unmarshal([]byte(`{"encryption_algorithm": "AES256_GCM", "sealing_algorithm": "RSA_OAEP_SHA512", "signature_algorithm": "HMAC_SHA256"}`), out)
	require.NoError(t, err, "the algorithm names must decode")
	require.Equal(t, &metadata.Encryption{EncryptionAlgorithm: metadata.AES256_GCM, SealingAlgorithm: metadata.RSA_OAEP_SHA512, SignatureAlgorithm: metadata.HMAC_SHA256}, out, "each algorithm must decode into its field")

	err = json.Unmarshal([]byte(`{"encryption_algorithm": "ROT13"}`), out)
	require.Error(t, err, "an unknown algorithm must be rejected")
}
