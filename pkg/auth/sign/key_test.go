package sign_test

import (
	"crypto"
	"crypto/mldsa"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

var notBefore = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func TestGenerate(t *testing.T) {
	lifetime := 16 * 24 * time.Hour

	key, err := sign.Generate(7, notBefore, lifetime, nil)
	require.NoError(t, err, "expected a signing key to be generated")

	require.Equal(t, uint32(7), key.Replica, "expected the key to record the replica that created it")
	require.Equal(t, sign.Algorithm, key.Algorithm, "expected the key to use ML-DSA-44")
	require.False(t, key.ID.IsZero(), "expected the key to have an ID")
	require.Len(t, key.Public, mldsa.MLDSA44().PublicKeySize(), "expected the public key to be the size of an ML-DSA-44 public key")

	require.Equal(t, notBefore, key.NotBefore, "expected the key to be valid from the given time")
	require.Equal(t, notBefore.Add(lifetime), key.NotAfter, "expected the key to expire after its lifetime")
	require.NotNil(t, key.Version, "expected the key to have a version")
	require.Equal(t, key.Created, key.Version.Created, "expected the version to be set to the creation time of the key")

	// The seed is written as the 32 bytes of an ML-DSA-44 seed.
	dir := t.TempDir()
	require.NoError(t, key.WriteSeed(dir), "expected the seed to be written")
	info, err := os.Stat(key.SeedPath(dir))
	require.NoError(t, err, "expected the seed file to exist")
	require.Equal(t, int64(sign.SeedSize), info.Size(), "expected the seed file to hold exactly one seed")
}

func TestValid(t *testing.T) {
	key, err := sign.Generate(1, notBefore, time.Hour, nil)
	require.NoError(t, err, "expected a signing key to be generated")

	testCases := []struct {
		name     string
		at       time.Time
		expected bool
	}{
		{"BeforeNotBefore", notBefore.Add(-time.Nanosecond), false},
		{"AtNotBefore", notBefore, true},
		{"Inside", notBefore.Add(30 * time.Minute), true},
		{"BeforeNotAfter", notBefore.Add(time.Hour - time.Nanosecond), true},
		{"AtNotAfter", notBefore.Add(time.Hour), false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, key.Valid(tc.at), "expected the key validity at %s to be %t", tc.at, tc.expected)
		})
	}
}

func TestSigner(t *testing.T) {
	t.Run("SignaturesVerifyWithRecord", func(t *testing.T) {
		// A token signed with the seed must verify with the public key of the record,
		// since the record is what other replicas use to verify it.
		key, err := sign.Generate(1, notBefore, time.Hour, nil)
		require.NoError(t, err, "expected a signing key to be generated")

		signer, err := key.Signer()
		require.NoError(t, err, "expected the signer to be derived from the seed of the key")

		message := []byte("header.claims")
		signature, err := signer.Sign(nil, message, crypto.Hash(0))
		require.NoError(t, err, "expected the message to be signed")

		public, err := mldsa.NewPublicKey(mldsa.MLDSA44(), key.Public)
		require.NoError(t, err, "expected the record's public key to parse")
		require.NoError(t, mldsa.Verify(public, message, signature, nil), "expected the signature to verify with the record's public key")
	})

	t.Run("RecordWithoutSeed", func(t *testing.T) {
		// A record read back from the store has no seed until its seed file is read.
		key, err := sign.Generate(1, notBefore, time.Hour, nil)
		require.NoError(t, err, "expected a signing key to be generated")

		data, err := lani.Marshal(key)
		require.NoError(t, err, "expected the record to be marshaled")

		record := &sign.Key{}
		require.NoError(t, lani.Unmarshal(data, record), "expected the record to unmarshal")

		_, err = record.Signer()
		require.ErrorIs(t, err, sign.ErrMissingSeed, "expected a record without its seed file read to have no signer")
	})

	t.Run("SeedOfAnotherKey", func(t *testing.T) {
		a, err := sign.Generate(1, notBefore, time.Hour, nil)
		require.NoError(t, err, "expected a signing key to be generated")

		b, err := sign.Generate(1, notBefore, time.Hour, nil)
		require.NoError(t, err, "expected another signing key to be generated")

		// The seed of b is moved to the path of a, so that reading the seed of a loads the
		// seed of b.
		dir := t.TempDir()
		require.NoError(t, b.WriteSeed(dir), "expected the seed of the other key to be written")
		require.NoError(t, os.Rename(b.SeedPath(dir), a.SeedPath(dir)), "expected the seed file to be moved for the test")

		record := &sign.Key{ID: a.ID, Public: a.Public}
		require.NoError(t, record.ReadSeed(dir), "expected the seed file of the record to be read")

		_, err = record.Signer()
		require.ErrorIs(t, err, sign.ErrSeedMismatch, "expected a seed that is not the key's seed to be rejected")
	})
}

func TestSeedFiles(t *testing.T) {
	t.Run("RoundTrip", func(t *testing.T) {
		key, err := sign.Generate(1, notBefore, time.Hour, nil)
		require.NoError(t, err, "expected a signing key to be generated")

		dir := filepath.Join(t.TempDir(), "honu", "secret")
		require.NoError(t, key.WriteSeed(dir), "expected the seed to be written")

		dirInfo, err := os.Stat(dir)
		require.NoError(t, err, "expected the seed directory to exist")
		require.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm(), "expected the seed directory to have mode 0700")

		info, err := os.Stat(key.SeedPath(dir))
		require.NoError(t, err, "expected the seed file to exist")
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "expected the seed file to have mode 0600")

		// Reading the seed into a record that has only its ID gives a signer for the record.
		record := &sign.Key{ID: key.ID, Public: key.Public}
		require.NoError(t, record.ReadSeed(dir), "expected the seed to be read back")
		_, err = record.Signer()
		require.NoError(t, err, "expected the seed read from disk to produce the public key of the record")
	})

	t.Run("Missing", func(t *testing.T) {
		record := &sign.Key{ID: ulid.Make()}
		err := record.ReadSeed(t.TempDir())
		require.ErrorIs(t, err, os.ErrNotExist, "expected a missing seed file to report that it does not exist")
	})

	t.Run("Permissions", func(t *testing.T) {
		key, err := sign.Generate(1, notBefore, time.Hour, nil)
		require.NoError(t, err, "expected a signing key to be generated")

		dir := t.TempDir()
		require.NoError(t, key.WriteSeed(dir), "expected the seed to be written")
		require.NoError(t, os.Chmod(key.SeedPath(dir), 0o644), "expected the mode to be changed for the test")

		record := &sign.Key{ID: key.ID}
		require.ErrorIs(t, record.ReadSeed(dir), sign.ErrSeedPermissions, "expected a seed readable by others to be rejected")
	})

	t.Run("Size", func(t *testing.T) {
		key, err := sign.Generate(1, notBefore, time.Hour, nil)
		require.NoError(t, err, "expected a signing key to be generated")

		// A seed file that is not exactly one seed is rejected when it is read.
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(key.SeedPath(dir), make([]byte, sign.SeedSize-1), 0o600), "expected a short seed file to be created for the test")

		record := &sign.Key{ID: key.ID}
		require.ErrorIs(t, record.ReadSeed(dir), sign.ErrSeedSize, "expected a short seed file to be rejected")
	})
}

func TestKeyLani(t *testing.T) {
	key, err := sign.Generate(9, notBefore, 16*24*time.Hour, &metadata.Version{
		Scalar: lamport.Scalar{PID: 9, VID: 2},
		Region: region.GCP_US_EAST_1B,
	})
	require.NoError(t, err, "expected a signing key to be generated")

	data, err := lani.Marshal(key)
	require.NoError(t, err, "expected the key to be marshaled")

	decoded := &sign.Key{}
	require.NoError(t, lani.Unmarshal(data, decoded), "expected the key to unmarshal")
	require.Equal(t, key.ID, decoded.ID, "expected the ID to round trip")
	require.Equal(t, key.Replica, decoded.Replica, "expected the replica to round trip")
	require.Equal(t, key.Algorithm, decoded.Algorithm, "expected the algorithm to round trip")
	require.Equal(t, key.Public, decoded.Public, "expected the public key to round trip")
	require.True(t, key.NotBefore.Equal(decoded.NotBefore), "expected NotBefore to round trip")
	require.True(t, key.NotAfter.Equal(decoded.NotAfter), "expected NotAfter to round trip")
	require.Equal(t, key.Version.Scalar, decoded.Version.Scalar, "expected the version to round trip")
}
