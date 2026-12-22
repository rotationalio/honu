package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	_ "go.rtnl.ai/honu/pkg/auth/password/passwordtest"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// The signing key that a replica uses is its own key that is valid at the time, with the
// latest not before time. Keys of other replicas are never used, even when they are
// valid, because their seeds are not held by this replica.
func TestSigningKeyLookup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	conf := config.Config{
		PID:    3,
		Region: region.DEVELOPMENT,
		Store:  config.StoreConfig{DataDir: dir},
	}

	dbs, err := OpenDatabases(&conf)
	require.NoError(t, err, "expected the registry to open")
	defer dbs.Close()

	list, err := dbs.System().SigningKeys()
	require.NoError(t, err, "expected the signing keys to be listed")
	require.Len(t, list, 1, "expected a fresh replica to have one signing key")
	own := list[0]

	t.Run("OwnKeyWithSeed", func(t *testing.T) {
		key, err := dbs.SigningKey(time.Now())
		require.NoError(t, err, "expected the signing key of the replica to be found")
		require.Equal(t, own.ID, key.ID, "expected the replica's own key to be used")
		require.Equal(t, uint32(3), key.Replica, "expected the key to belong to the replica")

		_, err = key.Signer()
		require.NoError(t, err, "expected the key to hold its seed so that it can sign")
	})

	t.Run("ValidFromWholeSecond", func(t *testing.T) {
		require.Zero(t, own.NotBefore.Nanosecond(), "expected the key to be valid from the start of a second, since tokens are issued in whole seconds")

		// The lookup of a token issued now is at the start of the current second.
		now := time.Now().UTC().Truncate(time.Second)
		require.True(t, own.Valid(now), "expected the key to be valid for a token issued in the second that it was created")

		_, err := dbs.SigningKey(now)
		require.NoError(t, err, "expected the key to be found at the start of the second that it was created")
	})

	t.Run("NoValidKeyAfterExpiry", func(t *testing.T) {
		_, err := dbs.SigningKey(own.NotAfter.Add(time.Hour))
		require.ErrorIs(t, err, ErrNoSigningKeys, "expected no key to be found once every key of the replica has expired")
	})

	t.Run("RetrieveByID", func(t *testing.T) {
		key, err := dbs.System().RetrieveSigningKey(own.ID)
		require.NoError(t, err, "expected the replica's own key to be retrieved by its ID")
		require.Equal(t, own.ID, key.ID, "expected the retrieved key to have the requested ID")
		require.Equal(t, own.Replica, key.Replica, "expected the retrieved key to belong to the same replica")

		_, err = key.Signer()
		require.Error(t, err, "expected a retrieved key to have no seed, so that it cannot sign")

		_, err = dbs.System().RetrieveSigningKey(ulid.Make())
		require.ErrorIs(t, err, ErrSigningKeyNotFound, "expected a key that does not exist to be not found")
	})

	t.Run("IgnoresOtherReplicas", func(t *testing.T) {
		// A key of another replica that is valid later than the own key, so that it would
		// win if it were considered.
		other, err := sign.Generate(9, own.NotBefore.Add(time.Second), 24*time.Hour, nil)
		require.NoError(t, err, "expected another replica's key to be generated")
		require.NoError(t, dbs.System().createSigningKey(other), "expected another replica's key to be stored")

		at := own.NotBefore.Add(2 * time.Second)
		require.True(t, other.Valid(at), "expected the other replica's key to be valid for the test")

		key, err := dbs.SigningKey(at)
		require.NoError(t, err, "expected the replica's own key to be found")
		require.Equal(t, own.ID, key.ID, "expected a later key of another replica to be ignored")
	})
}
