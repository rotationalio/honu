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

// Every encryption algorithm in code order, with its name.
var encryptionAlgorithms = []struct {
	alg  metadata.EncryptionAlgorithm
	name string
}{
	{metadata.Plaintext, "PLAINTEXT"},
	{metadata.RSA_OAEP_SHA256, "RSA_OAEP_SHA256"},
	{metadata.RSA_OAEP_SHA512, "RSA_OAEP_SHA512"},
	{metadata.HPKE_X25519, "HPKE_X25519"},
	{metadata.HPKE_P256, "HPKE_P256"},
	{metadata.HPKE_P384, "HPKE_P384"},
	{metadata.HPKE_MLKEM768_X25519, "HPKE_MLKEM768_X25519"},
	{metadata.HPKE_MLKEM768_P256, "HPKE_MLKEM768_P256"},
	{metadata.HPKE_MLKEM1024_P384, "HPKE_MLKEM1024_P384"},
	{metadata.HPKE_MLKEM768, "HPKE_MLKEM768"},
	{metadata.HPKE_MLKEM1024, "HPKE_MLKEM1024"},
	{metadata.AES256_GCM, "AES256_GCM"},
	{metadata.AES192_GCM, "AES192_GCM"},
	{metadata.AES128_GCM, "AES128_GCM"},
	{metadata.CHACHA20_POLY1305, "CHACHA20_POLY1305"},
	{metadata.XCHACHA20_POLY1305, "XCHACHA20_POLY1305"},
	{metadata.HMAC_SHA256, "HMAC_SHA256"},
	{metadata.HMAC_SHA512, "HMAC_SHA512"},
	{metadata.ED25519, "ED25519"},
	{metadata.ECDSA_P256_SHA256, "ECDSA_P256_SHA256"},
	{metadata.ECDSA_P384_SHA384, "ECDSA_P384_SHA384"},
	{metadata.RSA_PSS_SHA256, "RSA_PSS_SHA256"},
	{metadata.ML_DSA_44, "ML_DSA_44"},
	{metadata.ML_DSA_65, "ML_DSA_65"},
	{metadata.ML_DSA_87, "ML_DSA_87"},
}

func TestEncryptionAlgorithm(t *testing.T) {
	testCase := &TestEnumCase{
		Name:     "EncryptionAlgorithm",
		Unknowns: "UNKNOWN",
		ICase:    true,
		ISpace:   true,
		Parse:    func(s string) (TestEnum, error) { return metadata.ParseEncryptionAlgorithm(s) },
		New:      func(i uint8) Serializable { val := metadata.EncryptionAlgorithm(i); return &val },
	}
	for _, ea := range encryptionAlgorithms {
		testCase.Values = append(testCase.Values, ea.alg)
		testCase.Strings = append(testCase.Strings, ea.name)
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
	for _, ea := range encryptionAlgorithms {
		alg := ea.alg
		t.Run(ea.name, func(t *testing.T) {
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
	require.ErrorIs(t, err, metadata.ErrUnknownEncryptionAlgorithm, "an unknown algorithm must be rejected")
}

// Each algorithm's code is in the range of its role, so that exactly one of IsSealing,
// IsEncryption, and IsSignature reports it, and unknown codes have no role.
func TestEncryptionAlgorithmRoles(t *testing.T) {
	for _, ea := range encryptionAlgorithms {
		t.Run(ea.name, func(t *testing.T) {
			code := ea.alg.Value()
			roles := map[string]bool{
				"sealing":    ea.alg.IsSealing(),
				"encryption": ea.alg.IsEncryption(),
				"signature":  ea.alg.IsSignature(),
			}

			var expected string
			switch {
			case code == 0:
				expected = ""
			case code <= 100:
				expected = "sealing"
			case code <= 200:
				expected = "encryption"
			default:
				expected = "signature"
			}

			for role, ok := range roles {
				require.Equal(t, role == expected, ok, "code %d must have only the role of its range (%q), not %q", code, expected, role)
			}
		})
	}

	// Unused codes inside each range have no role.
	for _, code := range []uint8{11, 100, 106, 200, 210, 255} {
		alg := metadata.EncryptionAlgorithm(code)
		require.False(t, alg.IsSealing() || alg.IsEncryption() || alg.IsSignature(), "unused code %d must not be a known algorithm of any role", code)
		require.Equal(t, "UNKNOWN", alg.String(), "unused code %d must not have a name", code)
	}
}
