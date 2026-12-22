package store

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/ulid"
)

// An entry of the signing key index, with the index key as it is stored.
type signingIndexEntry struct {
	key []byte
	id  ulid.ULID
}

// Returns the entries of the signing key index of the system store, in index order.
func indexEntries(t *testing.T, s *Store) []signingIndexEntry {
	t.Helper()

	tx, err := s.begin(false)
	require.NoError(t, err, "expected a read transaction on the system store")
	defer tx.Rollback()

	bkt := tx.Bucket(SystemSigning[:])
	require.NotNil(t, bkt, "expected the system store to have the signing keys collection")

	index := bkt.Bucket(SystemSigningIndex[:])
	require.NotNil(t, index, "expected the signing keys collection to have an index")

	var entries []signingIndexEntry
	err = index.ForEach(func(k, v []byte) error {
		var entry signingIndexEntry
		entry.key = bytes.Clone(k)
		copy(entry.id[:], v)
		entries = append(entries, entry)
		return nil
	})
	require.NoError(t, err, "expected the index entries to be read")
	return entries
}

// The index has an entry for every signing key record, at the key the layout gives, and
// the entry names the key that it indexes.
func TestSigningIndex(t *testing.T) {
	a := openReplica(t, 3)
	own, err := a.SigningKey(time.Now())
	require.NoError(t, err, "expected replica A to have a signing key")

	t.Run("CreatedKey", func(t *testing.T) {
		indexKey, _ := own.Keys(nil)

		entries := indexEntries(t, a.System())
		require.Len(t, entries, 1, "expected the key that the replica created on boot to have one index entry")
		require.Equal(t, indexKey[0], entries[0].key, "expected the index key to hold the replica, expiry, and ID of the key")
		require.Equal(t, own.ID, entries[0].id, "expected the index entry to name the key")
	})

	t.Run("RotatedKey", func(t *testing.T) {
		// Within the lead time of the expiry, the replica creates the successor, which is
		// valid from the expiry of the current key.
		now := own.NotAfter.Add(-time.Minute)
		lifetime := own.NotAfter.Sub(own.NotBefore)
		require.NoError(t, a.System().EnsureSigningKey(a.secretDirectory(), now, lifetime, 24*time.Hour), "expected the successor to be created")

		entries := indexEntries(t, a.System())
		require.Len(t, entries, 2, "expected the successor to have its own index entry")

		var found bool
		for _, entry := range entries {
			if entry.id != own.ID {
				found = true
			}
		}
		require.True(t, found, "expected an entry for a key other than the boot key")
	})

	t.Run("SortedByReplicaThenExpiry", func(t *testing.T) {
		// A key of another replica, expiring after the replica's own keys. Keys of this
		// store are written through putSigningKey, the same path the store uses.
		other, err := sign.Generate(9, own.NotBefore, 48*time.Hour, nil)
		require.NoError(t, err, "expected a key of another replica to be generated")

		tx, err := a.System().begin(true)
		require.NoError(t, err, "expected a write transaction on the system store")
		require.NoError(t, putSigningKey(tx, other), "expected the other replica's key to be indexed")
		require.NoError(t, tx.Commit(), "expected the other replica's key to commit")

		entries := indexEntries(t, a.System())
		require.Len(t, entries, 3, "expected an entry for each of the three keys")
		for i := 1; i < len(entries); i++ {
			require.Less(t, bytes.Compare(entries[i-1].key, entries[i].key), 0, "expected index entries to be sorted by replica, then expiry")
		}
		require.Equal(t, other.ID, entries[len(entries)-1].id, "expected the key of replica 9 to sort after the keys of replica 3")
	})

	t.Run("EntriesPointAtRecords", func(t *testing.T) {
		for _, entry := range indexEntries(t, a.System()) {
			key, err := a.System().RetrieveSigningKey(entry.id)
			require.NoError(t, err, "expected the record of the indexed key %s to exist", entry.id)

			indexKey, _ := key.Keys(nil)
			require.Equal(t, indexKey[0], entry.key, "expected the index key of %s to match its record", entry.id)
		}
	})
}
