package store

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/auth/users"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

// Returns a system collection with a test-only unique index on one of its fields, in a
// write transaction that is rolled back when the test ends.
func indexedRecords(t *testing.T, id ulid.ULID, field string, fieldType metadata.FieldType) *Collection {
	t.Helper()
	system := openReplica(t, 3).System()

	tx, err := system.begin(true)
	require.NoError(t, err, "expected a write transaction on the system store")
	t.Cleanup(func() { tx.Rollback() })

	c := system.recordCollection(tx.Bucket(id[:]), id)
	idx := &metadata.Index{
		ID:    IndexID(id, field),
		Name:  field,
		Type:  metadata.UNIQUE,
		Field: &metadata.Field{Name: field, Type: fieldType},
	}
	c.Indexes = []*metadata.Index{idx}

	_, err = c.bkt.CreateBucket(idx.ID[:])
	require.NoError(t, err, "expected the index bucket to be created")
	return c
}

// Returns a version of a user record, without hashing a password.
func testUser(id ulid.ULID, username string, vid uint64, tombstone bool) userRecord {
	return userRecord{&users.User{
		ID:       id,
		Username: username,
		Version:  &metadata.Version{Scalar: lamport.Scalar{PID: 3, VID: vid}, Tombstone: tombstone},
	}}
}

// Returns the IDs that the username index has for the username.
func lookupUsername(t *testing.T, c *Collection, username string) []ulid.ULID {
	t.Helper()
	ids, err := c.Lookup("username", username)
	require.NoError(t, err, "expected the username to be looked up")
	return ids
}

func TestPutRecord(t *testing.T) {
	first, second := ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9"), ulid.MustParse("01JZ8V4X3B5N8R9T2K7M6P4Q1S")

	// Writes the record, which must be accepted without a conflict.
	put := func(t *testing.T, c *Collection, record systemRecord) {
		t.Helper()
		conflicts, err := c.putRecord(record, false)
		require.NoError(t, err, "expected the record to be stored")
		require.Empty(t, conflicts, "expected no conflicts")
	}

	t.Run("Indexed", func(t *testing.T) {
		c := indexedRecords(t, SystemUsers, "username", metadata.StringField)
		put(t, c, testUser(first, "reef", 1, false))
		require.Equal(t, []ulid.ULID{first}, lookupUsername(t, c, "reef"), "expected the username to be indexed")

		put(t, c, testUser(first, "reef", 2, false))
		require.Equal(t, []ulid.ULID{first}, lookupUsername(t, c, "reef"), "expected a new version to keep its username")

		put(t, c, testUser(first, "kelp", 3, false))
		require.Empty(t, lookupUsername(t, c, "reef"), "expected the old username to be removed")
		require.Equal(t, []ulid.ULID{first}, lookupUsername(t, c, "kelp"), "expected the new username to be indexed")
	})

	t.Run("Conflict", func(t *testing.T) {
		c := indexedRecords(t, SystemUsers, "username", metadata.StringField)
		put(t, c, testUser(first, "reef", 1, false))

		_, err := c.putRecord(testUser(second, "reef", 1, false), false)
		require.ErrorIs(t, err, errors.ErrUniqueConflict, "expected a duplicate username to be rejected")

		key, _ := latestVersion(c.bkt, second)
		require.Nil(t, key, "expected the rejected record not to be stored")
		require.Equal(t, []ulid.ULID{first}, lookupUsername(t, c, "reef"), "expected the index to be unchanged")
	})

	t.Run("Tombstone", func(t *testing.T) {
		c := indexedRecords(t, SystemUsers, "username", metadata.StringField)
		put(t, c, testUser(first, "reef", 1, false))
		put(t, c, testUser(first, "reef", 2, true))
		require.Empty(t, lookupUsername(t, c, "reef"), "expected a deleted record to have no entries")

		put(t, c, testUser(second, "reef", 1, false))
		require.Equal(t, []ulid.ULID{second}, lookupUsername(t, c, "reef"), "expected a deleted username to be reused")
	})

	t.Run("Replicated", func(t *testing.T) {
		c := indexedRecords(t, SystemUsers, "username", metadata.StringField)
		put(t, c, testUser(first, "reef", 2, false))

		conflicts, err := c.putRecord(testUser(second, "reef", 1, false), true)
		require.NoError(t, err, "expected a replicated record not to be rejected")
		require.Equal(t, []Conflict{{Index: "username", Winner: first, Loser: second}}, conflicts, "expected the later version to win")
		require.Equal(t, []ulid.ULID{first}, lookupUsername(t, c, "reef"), "expected the winner to keep the entry")

		conflicts, err = c.putRecord(testUser(second, "reef", 3, false), true)
		require.NoError(t, err, "expected a replicated record not to be rejected")
		require.Equal(t, []Conflict{{Index: "username", Winner: second, Loser: first, Replicated: true}}, conflicts, "expected the later version to win")
		require.Equal(t, []ulid.ULID{second}, lookupUsername(t, c, "reef"), "expected the winner to take the entry")
	})

	t.Run("Databases", func(t *testing.T) {
		c := indexedRecords(t, SystemDatabases, "owner", metadata.ULIDField)
		owner := ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9")

		database := func(id ulid.ULID, name string) databaseRecord {
			return databaseRecord{&metadata.Database{ID: id, Name: name, Owner: owner, Version: &metadata.Version{Scalar: lamport.Scalar{PID: 3, VID: 1}}}}
		}

		put(t, c, database(first, "reef"))
		_, err := c.putRecord(database(second, "kelp"), false)
		require.ErrorIs(t, err, errors.ErrUniqueConflict, "expected a duplicate owner to be rejected")
	})
}

// Checks that an index on a system collection is rebuilt from its records, which have
// no metadata.
func TestRebuildRecords(t *testing.T) {
	first, second, third := ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9"), ulid.MustParse("01JZ8V4X3B5N8R9T2K7M6P4Q1S"), ulid.MustParse("01JZ8V4X3B5N8R9T2K7M6P4Q2T")

	// Stores the record without maintaining the indexes.
	store := func(t *testing.T, bkt *bbolt.Bucket, record userRecord) {
		t.Helper()
		plain := &Collection{bkt: bkt}
		_, err := plain.putRecord(record, false)
		require.NoError(t, err, "expected the record to be stored")
	}

	t.Run("Backfill", func(t *testing.T) {
		c := indexedRecords(t, SystemUsers, "username", metadata.StringField)
		store(t, c.bkt, testUser(first, "reef", 1, false))
		store(t, c.bkt, testUser(second, "kelp", 1, false))
		store(t, c.bkt, testUser(second, "kelp", 2, true))

		require.NoError(t, c.rebuild(c.Indexes[0]), "expected the index to be rebuilt")
		require.Equal(t, []ulid.ULID{first}, lookupUsername(t, c, "reef"), "expected the live record to be indexed")
		require.Empty(t, lookupUsername(t, c, "kelp"), "expected the deleted record not to be indexed")
	})

	t.Run("Conflict", func(t *testing.T) {
		c := indexedRecords(t, SystemUsers, "username", metadata.StringField)
		store(t, c.bkt, testUser(first, "reef", 1, false))
		store(t, c.bkt, testUser(third, "reef", 1, false))

		require.ErrorIs(t, c.rebuild(c.Indexes[0]), errors.ErrUniqueConflict, "expected duplicate usernames to fail the rebuild")
	})
}
