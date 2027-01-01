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

// The reference for the indexed lookup: it lists every key and picks the key of the
// replica that is valid at now with the latest not before time, breaking ties by the
// greater key ID. It returns nil if no key is valid. The indexed lookup must agree with it.
func scanSigningKey(t *testing.T, s *Store, replica uint32, now time.Time) *sign.Key {
	t.Helper()

	list, err := s.SigningKeys()
	require.NoError(t, err, "expected the signing keys to be listed for the reference scan")

	var key *sign.Key
	for _, candidate := range list {
		if candidate.Replica != replica || !candidate.Valid(now) {
			continue
		}
		if key == nil || candidate.NotBefore.After(key.NotBefore) || (candidate.NotBefore.Equal(key.NotBefore) && bytes.Compare(candidate.ID[:], key.ID[:]) > 0) {
			key = candidate
		}
	}
	return key
}

// The indexed lookup finds the same key as the scan of every key, for the replicas and
// times that the keys make interesting, and the keys it finds are valid at the time.
func TestSigningKeyAt(t *testing.T) {
	s := openReplica(t, 3).System()

	// The boot key of replica 3 is valid from its not before time for the default lifetime.
	base := scanSigningKey(t, s, 3, time.Now())
	require.NotNil(t, base, "expected replica 3 to have a valid signing key at boot")

	// An overlapping key of replica 3 has a later not before time than the boot key, so
	// it wins wherever both are valid. The key after it starts at the expiry of the boot key.
	overlap, err := sign.Generate(3, base.NotBefore.Add(24*time.Hour), 16*24*time.Hour, nil)
	require.NoError(t, err, "expected an overlapping key of replica 3 to be generated")
	successor, err := sign.Generate(3, base.NotAfter, 16*24*time.Hour, nil)
	require.NoError(t, err, "expected the successor key of replica 3 to be generated")

	// Keys of another replica, which the lookup for replica 3 must never return.
	other, err := sign.Generate(9, base.NotBefore, 48*time.Hour, nil)
	require.NoError(t, err, "expected a key of replica 9 to be generated")

	// Two keys of replica 5 with the same not before time, so the tie is broken by the ID.
	tieA, err := sign.Generate(5, base.NotBefore, 24*time.Hour, nil)
	require.NoError(t, err, "expected the first tied key of replica 5 to be generated")
	tieB, err := sign.Generate(5, base.NotBefore, 24*time.Hour, nil)
	require.NoError(t, err, "expected the second tied key of replica 5 to be generated")

	tx, err := s.begin(true)
	require.NoError(t, err, "expected a write transaction on the system store")
	for _, key := range []*sign.Key{overlap, successor, other, tieA, tieB} {
		require.NoError(t, putSigningKey(tx, key), "expected the key %s to be stored with its index entry", key.ID)
	}
	require.NoError(t, tx.Commit(), "expected the keys to commit")

	t.Run("MatchesScan", func(t *testing.T) {
		list, err := s.SigningKeys()
		require.NoError(t, err, "expected the signing keys to be listed")

		// Each boundary of each key, one nanosecond either side, and a time after every key.
		var times []time.Time
		for _, key := range list {
			times = append(times, key.NotBefore.Add(-time.Nanosecond), key.NotBefore, key.NotBefore.Add(time.Nanosecond))
			times = append(times, key.NotAfter.Add(-time.Nanosecond), key.NotAfter, key.NotAfter.Add(time.Nanosecond))
		}
		times = append(times, time.Now(), base.NotAfter.Add(time.Hour*24*365))

		for _, replica := range []uint32{3, 5, 7, 9} {
			for _, at := range times {
				want := scanSigningKey(t, s, replica, at)
				got, err := s.signingKeyAt(replica, at, nil)
				if want == nil {
					require.ErrorIs(t, err, ErrNoSigningKeys, "expected no key of replica %d at %s", replica, at)
					continue
				}
				require.NoError(t, err, "expected a key of replica %d at %s", replica, at)
				require.Equal(t, want.ID, got.ID, "expected the indexed lookup to find the scanned key of replica %d at %s", replica, at)
			}
		}
	})

	t.Run("LatestNotBeforeWins", func(t *testing.T) {
		at := overlap.NotBefore.Add(time.Hour)
		key, err := s.signingKeyAt(3, at, nil)
		require.NoError(t, err, "expected a key of replica 3 where the overlapping keys are both valid")
		require.Equal(t, overlap.ID, key.ID, "expected the key with the latest not before time to win where keys overlap")
	})

	t.Run("OtherReplicaNotReturned", func(t *testing.T) {
		key, err := s.signingKeyAt(9, other.NotBefore, nil)
		require.NoError(t, err, "expected replica 9 to have its key at its not before time")
		require.Equal(t, other.ID, key.ID, "expected the lookup for replica 9 to find its own key")

		key, err = s.signingKeyAt(3, other.NotBefore, nil)
		require.NoError(t, err, "expected replica 3 to have a key at the time of the key of replica 9")
		require.NotEqual(t, other.ID, key.ID, "expected the key of replica 9 not to be returned for replica 3")
	})

	t.Run("TieBreaksByGreaterID", func(t *testing.T) {
		greater := tieA
		if bytes.Compare(tieB.ID[:], tieA.ID[:]) > 0 {
			greater = tieB
		}

		key, err := s.signingKeyAt(5, base.NotBefore, nil)
		require.NoError(t, err, "expected a key of replica 5 where the tied keys are valid")
		require.Equal(t, greater.ID, key.ID, "expected the tie on not before time to be broken by the greater key ID")
	})

	t.Run("ExpiredNotReturned", func(t *testing.T) {
		// After every key of replica 3 has expired, the lookup must not return any of them.
		at := successor.NotAfter
		_, err := s.signingKeyAt(3, at, nil)
		require.ErrorIs(t, err, ErrNoSigningKeys, "expected no key of replica 3 once every key has expired")

		// A replica with no keys at all has no key at any time.
		_, err = s.signingKeyAt(7, base.NotBefore, nil)
		require.ErrorIs(t, err, ErrNoSigningKeys, "expected no key of replica 7, which has no keys")
	})

	t.Run("ReplicatedKeysAreIndexed", func(t *testing.T) {
		// A replica that copies the signing keys of replica 3 finds them through its index
		// as well, since the copies are stored with their index entries.
		b := openReplica(t, 4).System()
		replicate(t, s, b, SystemSigning)

		for _, at := range []time.Time{overlap.NotBefore.Add(time.Hour), successor.NotBefore.Add(time.Hour)} {
			want := scanSigningKey(t, b, 3, at)
			require.NotNil(t, want, "expected the copied keys to hold a key of replica 3 at %s", at)

			got, err := b.signingKeyAt(3, at, nil)
			require.NoError(t, err, "expected the copied index to find a key of replica 3 at %s", at)
			require.Equal(t, want.ID, got.ID, "expected the copied index to find the same key as the scan at %s", at)
		}
	})
}
