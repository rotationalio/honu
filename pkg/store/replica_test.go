package store

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/auth/token"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// Opens a replica with its own data directory and process ID, and the admin user that
// every replica bootstraps from the same configuration.
func openReplica(t *testing.T, pid uint32) *Databases {
	t.Helper()
	conf := config.Config{
		PID:    pid,
		Region: region.DEVELOPMENT,
		Store:  config.StoreConfig{DataDir: filepath.Join(t.TempDir(), "data")},
		Auth:   config.AuthConfig{AdminUsername: "admin", AdminPassword: "stranger things have happened"},
	}

	dbs, err := OpenDatabases(&conf)
	require.NoError(t, err, "expected the replica to open")
	t.Cleanup(func() { dbs.Close() })
	return dbs
}

// Copies every record of a system collection from one replica to another, as the
// anti-entropy of the replication transport does. Records are copied as stored, so the
// destination keeps the versions of the source and its own. Signing keys are stored
// through putSigningKey, so that their index entries are copied with them.
func replicate(t *testing.T, from, to *Store, collection ulid.ULID) {
	t.Helper()

	type record struct{ key, value []byte }
	var records []record

	src, err := from.begin(false)
	require.NoError(t, err, "expected a read transaction on the source replica")
	err = src.Bucket(collection[:]).ForEach(func(k, v []byte) error {
		if v != nil {
			records = append(records, record{key: bytes.Clone(k), value: bytes.Clone(v)})
		}
		return nil
	})
	require.NoError(t, err, "expected the records of the source replica to be read")
	require.NoError(t, src.Rollback(), "expected the source transaction to close")

	dst, err := to.begin(true)
	require.NoError(t, err, "expected a write transaction on the destination replica")
	bkt := dst.Bucket(collection[:])
	require.NotNil(t, bkt, "expected the destination replica to have the collection")
	for _, r := range records {
		if collection == SystemSigning {
			// A signing key is stored with its index entry, as every write of a key is.
			key := &sign.Key{}
			require.NoError(t, object.UnmarshalSystem(object.Object(r.value), key), "expected the copied signing key to decode")
			require.NoError(t, putSigningKey(dst, key), "expected the copied signing key to be stored with its index entry")
			continue
		}
		require.NoError(t, bkt.Put(r.key, r.value), "expected the record to be stored in the destination")
	}
	require.NoError(t, dst.Commit(), "expected the copied records to commit")
}

// Replicas that boot together each create the admin user with the fixed ID. After their
// users replicate, both hold one live admin user with that ID.
func TestCrossReplicaAdmin(t *testing.T) {
	a := openReplica(t, 3)
	b := openReplica(t, 9)

	replicate(t, a.System(), b.System(), SystemUsers)
	replicate(t, b.System(), a.System(), SystemUsers)

	for name, dbs := range map[string]*Databases{"A": a, "B": b} {
		count, err := dbs.System().CountUsers()
		require.NoError(t, err, "expected the users of replica %s to be counted", name)
		require.Equal(t, 1, count, "expected replica %s to have one live admin user after replication", name)

		user, err := dbs.System().FindUser("admin")
		require.NoError(t, err, "expected replica %s to find the admin user by username", name)
		require.Equal(t, AdminUserID, user.ID, "expected replica %s to have the admin user with the fixed ID", name)
	}
}

// A key that a replica creates reaches another replica as its public record, which is
// enough for the other replica to verify its tokens, but not to sign with it. A key that
// is near expiry is followed by a successor that is valid from the expiry of the key.
func TestCrossReplicaKeys(t *testing.T) {
	a := openReplica(t, 3)
	b := openReplica(t, 9)

	own, err := a.SigningKey(time.Now())
	require.NoError(t, err, "expected replica A to have a signing key")

	// Within the lead time of the key's expiry, replica A creates the successor.
	now := own.NotAfter.Add(-time.Minute)
	lifetime := own.NotAfter.Sub(own.NotBefore)
	require.NoError(t, a.System().EnsureSigningKey(a.secretDirectory(), now, lifetime, 24*time.Hour), "expected replica A to create its next key")

	list, err := a.System().SigningKeys()
	require.NoError(t, err, "expected the keys of replica A to be listed")
	var next *sign.Key
	for _, key := range list {
		if key.Replica == 3 && key.NotBefore.Equal(own.NotAfter) {
			next = key
		}
	}
	require.NotNil(t, next, "expected a successor of replica A's key that is valid from the expiry of the key")
	require.True(t, next.NotBefore.After(now), "expected the successor to be valid after the time it was created")

	replicate(t, a.System(), b.System(), SystemSigning)

	for _, id := range []ulid.ULID{own.ID, next.ID} {
		key, err := b.System().RetrieveSigningKey(id)
		require.NoError(t, err, "expected replica B to have replica A's key %s after replication", id)
		require.Equal(t, uint32(3), key.Replica, "expected the key to belong to replica A")

		_, err = key.Signer()
		require.Error(t, err, "expected replica B to have only the public key of %s, not its seed", id)
	}
}

// A token signed with the key of replica A is verified by replica B once the key has
// replicated, and the user it names exists on B. Before the key replicates, B does not
// know the key, so the token is rejected as unknown.
func TestCrossReplicaToken(t *testing.T) {
	a := openReplica(t, 3)
	b := openReplica(t, 9)

	now := time.Now().UTC().Truncate(time.Second)
	key, err := a.SigningKey(now)
	require.NoError(t, err, "expected replica A to have a signing key")

	compact, err := token.Sign(key, token.Claims{
		Subject:   AdminUserID.String(),
		Issuer:    "3",
		Audience:  metadata.SystemDatabase,
		IssuedAt:  now,
		NotBefore: now,
		ExpiresAt: now.Add(time.Hour),
	})
	require.NoError(t, err, "expected the token of replica A to be signed")

	// lookup finds the key of a replica the way the server middleware does.
	lookup := func(id ulid.ULID) (*sign.Key, error) {
		key, err := b.System().RetrieveSigningKey(id)
		if errors.Is(err, ErrSigningKeyNotFound) {
			return nil, nil
		}
		return key, err
	}

	_, err = token.Verify(lookup, compact, now)
	require.ErrorIs(t, err, token.ErrUnknownKey, "expected replica B to reject the token before the key replicates")

	replicate(t, a.System(), b.System(), SystemSigning)
	replicate(t, a.System(), b.System(), SystemUsers)

	claims, err := token.Verify(lookup, compact, now)
	require.NoError(t, err, "expected replica B to accept the token of replica A after the key replicates")
	require.Equal(t, AdminUserID.String(), claims.Subject, "expected the token to name the admin user")

	_, err = b.System().RetrieveUser(AdminUserID)
	require.NoError(t, err, "expected the user named by the token to exist on replica B")
}
