package store_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/store"
)

func TestEnsureSigningKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	secret := filepath.Join(dir, "honu", "secret")
	lifetime := 16 * 24 * time.Hour
	lead := 24 * time.Hour

	// Opening the registry ensures the replica has a key that is valid now.
	dbs := openWith(t, adminConfig(dir, uint32(testPID), false))
	defer dbs.Close()
	system := dbs.System()

	list, err := system.SigningKeys()
	require.NoError(t, err, "expected the signing keys to be listed")
	require.Len(t, list, 1, "expected a fresh replica to have one signing key")
	first := list[0]

	t.Run("BootCreatesValidKey", func(t *testing.T) {
		require.Equal(t, uint32(testPID), first.Replica, "expected the key to belong to the replica")
		require.Equal(t, sign.Algorithm, first.Algorithm, "expected the key to use ML-DSA-44")
		require.True(t, first.Valid(time.Now()), "expected the key to be valid when the replica boots")
		require.Equal(t, lifetime, first.NotAfter.Sub(first.NotBefore), "expected the key to last for the default key lifetime")
	})

	t.Run("SeedFile", func(t *testing.T) {
		dirInfo, err := os.Stat(secret)
		require.NoError(t, err, "expected the secret directory to exist")
		require.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm(), "expected the secret directory to have mode 0700")

		info, err := os.Stat(first.SeedPath(secret))
		require.NoError(t, err, "expected the seed file of the key to exist")
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "expected the seed file to have mode 0600")

		require.NoError(t, first.ReadSeed(secret), "expected the seed to be read from the secret directory")
		_, err = first.Signer()
		require.NoError(t, err, "expected the stored seed to produce the public key of the record")
	})

	t.Run("NoRotationBeforeLead", func(t *testing.T) {
		// One second before the lead time, the current key is not yet due for rotation.
		before := first.NotAfter.Add(-lead - time.Second)
		require.NoError(t, system.EnsureSigningKey(secret, before, lifetime, lead), "expected the key check to succeed")

		list, err := system.SigningKeys()
		require.NoError(t, err, "expected the signing keys to be listed")
		require.Len(t, list, 1, "expected no rotation before the lead time")
	})

	var next *sign.Key
	t.Run("RotationAtLead", func(t *testing.T) {
		// At the lead time, the next key is created to start when the current key expires.
		due := first.NotAfter.Add(-lead)
		require.NoError(t, system.EnsureSigningKey(secret, due, lifetime, lead), "expected the rotation to succeed")

		list, err := system.SigningKeys()
		require.NoError(t, err, "expected the signing keys to be listed")
		require.Len(t, list, 2, "expected the next key to be created at the lead time")

		for _, key := range list {
			if key.ID != first.ID {
				next = key
			}
		}
		require.NotNil(t, next, "expected the new key to be in the list")

		require.True(t, next.NotBefore.Equal(first.NotAfter), "expected the next key to be valid from the expiry of the current key")
		require.Equal(t, lifetime, next.NotAfter.Sub(next.NotBefore), "expected the next key to last for the key lifetime")
		require.Equal(t, uint32(testPID), next.Replica, "expected the next key to belong to the replica")

		require.NoError(t, next.ReadSeed(secret), "expected the seed of the next key to be written before its record")
		_, err = next.Signer()
		require.NoError(t, err, "expected the stored seed of the next key to produce its public key")
	})

	t.Run("RotationIsIdempotent", func(t *testing.T) {
		due := first.NotAfter.Add(-lead)
		require.NoError(t, system.EnsureSigningKey(secret, due, lifetime, lead), "expected the second check to succeed")
		require.NoError(t, system.EnsureSigningKey(secret, due.Add(time.Hour), lifetime, lead), "expected a later check to succeed")

		list, err := system.SigningKeys()
		require.NoError(t, err, "expected the signing keys to be listed")
		require.Len(t, list, 2, "expected repeated checks not to create another successor")
	})

	t.Run("NewKeyAfterExpiry", func(t *testing.T) {
		// After both keys have expired, the replica creates a key that is valid from now.
		now := next.NotAfter.Add(time.Hour)
		require.NoError(t, system.EnsureSigningKey(secret, now, lifetime, lead), "expected a key to be created after expiry")

		list, err := system.SigningKeys()
		require.NoError(t, err, "expected the signing keys to be listed")
		require.Len(t, list, 3, "expected a new key when no key is valid")

		var created *sign.Key
		for _, key := range list {
			if key.ID != first.ID && key.ID != next.ID {
				created = key
			}
		}
		require.NotNil(t, created, "expected the new key to be in the list")
		require.True(t, created.NotBefore.Equal(now), "expected the new key to be valid from the time it was created")
		require.True(t, created.Valid(now), "expected the new key to be valid at the time it was created")
	})
}

// A key whose seed is gone, as after a restore from a backup, cannot sign: a new key
// replaces it, including a successor that has not started yet.
func TestSigningKeyWithoutSeed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	secret := filepath.Join(dir, "honu", "secret")
	lifetime := 16 * 24 * time.Hour
	lead := 24 * time.Hour

	dbs := openWith(t, adminConfig(dir, uint32(testPID), false))
	defer dbs.Close()
	system := dbs.System()

	first, err := dbs.SigningKey(time.Now())
	require.NoError(t, err, "could not get the signing key")

	// Create the successor of the first key, then remove both seeds.
	due := first.NotAfter.Add(-lead)
	require.NoError(t, system.EnsureSigningKey(secret, due, lifetime, lead), "could not rotate the key")
	require.NoError(t, os.RemoveAll(secret), "could not remove the seeds")

	_, err = dbs.SigningKey(time.Now())
	require.ErrorIs(t, err, store.ErrNoSigningKeys, "expected no key that can sign")

	now := time.Now()
	require.NoError(t, system.EnsureSigningKey(secret, now, 2*lifetime, lead), "could not replace the key")
	created, err := dbs.SigningKey(now)
	require.NoError(t, err, "expected a key that can sign")
	require.NotEqual(t, first.ID, created.ID, "expected a new key")

	// When the seedless successor starts, it is still not used.
	later, err := dbs.SigningKey(first.NotAfter.Add(time.Minute))
	require.NoError(t, err, "expected a key that can sign")
	require.Equal(t, created.ID, later.ID, "expected the key with a seed")

	list, err := system.SigningKeys()
	require.NoError(t, err, "could not list the signing keys")
	require.Len(t, list, 3, "expected the old public keys to be kept")
}

func TestEnsureSigningKeyReadOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	dbs := openWith(t, adminConfig(dir, uint32(testPID), false))
	require.NoError(t, dbs.Close(), "expected the registry to close")

	conf := adminConfig(dir, uint32(testPID), false)
	conf.Store.ReadOnly = true
	ro := openWith(t, conf)
	defer ro.Close()

	secret := filepath.Join(dir, "honu", "secret")
	require.NoError(t, ro.System().EnsureSigningKey(secret, time.Now().Add(365*24*time.Hour), 16*24*time.Hour, 24*time.Hour), "expected a read-only replica to do nothing")

	list, err := ro.System().SigningKeys()
	require.NoError(t, err, "expected the signing keys to be listed")
	require.Len(t, list, 1, "expected a read-only replica not to create a key")
}
