package store_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/auth/password"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

func TestCreateUser(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	t.Run("StoresHashNotPassword", func(t *testing.T) {
		user, err := system.CreateUser("admin", "correct horse battery")
		require.NoError(t, err, "expected a user with a username and password to be created")
		require.NotEqual(t, "correct horse battery", user.Password, "expected the plaintext password not to be stored")
		require.True(t, strings.HasPrefix(user.Password, "$argon2id$"), "expected the password to be stored as an argon2id hash, got %q", user.Password)

		ok, err := password.Verify("correct horse battery", user.Password)
		require.NoError(t, err, "expected the stored hash to verify without an error")
		require.True(t, ok, "expected the stored hash to match the password")
	})

	t.Run("MissingFields", func(t *testing.T) {
		_, err := system.CreateUser("", "")
		var verrs errors.ValidationErrors
		require.ErrorAs(t, err, &verrs, "expected a user without a username or password to be rejected with validation errors")
		require.Len(t, verrs, 2, "expected every missing field to be reported in one error")
	})

	t.Run("NotSystemStore", func(t *testing.T) {
		require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "expected a database to be created for the test")
		db, err := dbs.Get("reef")
		require.NoError(t, err, "expected the database store to open")

		_, err = db.CreateUser("admin", "secret")
		require.ErrorIs(t, err, store.ErrNotSystem, "expected users to be refused on a database store")
	})
}

func TestRetrieveUser(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	created, err := system.CreateUser("admin", "secret")
	require.NoError(t, err, "expected the user to be created")

	t.Run("ByID", func(t *testing.T) {
		user, err := system.RetrieveUser(created.ID)
		require.NoError(t, err, "expected the user to be retrieved by ID")
		require.Equal(t, created.ID, user.ID, "expected the retrieved user to have the same ID")
		require.Equal(t, "admin", user.Username, "expected the retrieved user to have the same username")
		require.Equal(t, created.Password, user.Password, "expected the retrieved user to have the same password hash")
		require.Equal(t, created.Version.Scalar, user.Version.Scalar, "expected the retrieved user to have the same version")
	})

	t.Run("ByUsername", func(t *testing.T) {
		user, err := system.RetrieveUser("admin")
		require.NoError(t, err, "expected the user to be retrieved by username")
		require.Equal(t, created.ID, user.ID, "expected the username to find the same user")
	})

	t.Run("NotFound", func(t *testing.T) {
		_, err := system.RetrieveUser(ulid.Make())
		require.ErrorIs(t, err, store.ErrUserNotFound, "expected an unknown ID to report that the user does not exist")

		_, err = system.RetrieveUser("nobody")
		require.ErrorIs(t, err, store.ErrUserNotFound, "expected an unknown username to report that the user does not exist")
	})
}

func TestCountUsers(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	count, err := system.CountUsers()
	require.NoError(t, err, "expected users to be counted in a new system store")
	require.Equal(t, 0, count, "expected a new system store to have no users")

	for _, name := range []string{"admin", "reader"} {
		_, err = system.CreateUser(name, "secret")
		require.NoError(t, err, "expected user %s to be created", name)
	}

	count, err = system.CountUsers()
	require.NoError(t, err, "expected users to be counted after creating them")
	require.Equal(t, 2, count, "expected the count to include every created user")
}

func TestUserLani(t *testing.T) {
	t.Run("RoundTrip", func(t *testing.T) {
		// The times are fixed and in UTC, since lani stores them at nanosecond precision
		// in UTC and the comparison must not depend on the clock.
		created := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		user := &store.User{
			ID:       ulid.Make(),
			Username: "admin",
			Password: "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA",
			Version: &metadata.Version{
				Scalar:  lamport.Scalar{PID: 7, VID: 3},
				Region:  region.GCP_US_EAST_1B,
				Created: created,
			},
			Created:  created,
			Modified: created,
		}

		data, err := object.MarshalSystem(user)
		require.NoError(t, err, "expected the user to be marshaled as a system object")

		decoded := &store.User{}
		require.NoError(t, object.UnmarshalSystem(data, decoded), "expected the user to unmarshal from a system object")
		require.Equal(t, user.ID, decoded.ID, "expected the ID to round trip")
		require.Equal(t, user.Username, decoded.Username, "expected the username to round trip")
		require.Equal(t, user.Password, decoded.Password, "expected the password hash to round trip")
		require.Equal(t, user.Version.Scalar, decoded.Version.Scalar, "expected the version to round trip")
		require.True(t, user.Created.Equal(decoded.Created), "expected the created time to round trip")
		require.True(t, user.Modified.Equal(decoded.Modified), "expected the modified time to round trip")
	})

	t.Run("NilVersion", func(t *testing.T) {
		// A nil version is encoded with a not nil bool and no struct.
		user := &store.User{ID: ulid.Make(), Username: "admin", Password: "hash"}
		data, err := object.MarshalSystem(user)
		require.NoError(t, err, "expected a user without a version to marshal")

		decoded := &store.User{}
		require.NoError(t, object.UnmarshalSystem(data, decoded), "expected a user without a version to unmarshal")
		require.Nil(t, decoded.Version, "expected a nil version to round trip as nil")
	})
}

// Writes a new version of the user to the users collection of the system store, for
// tests that need a user with more than one version or a deleted user. The version is
// a tombstone when deleted is true, as deletion writes it.
func writeUserVersion(t *testing.T, system *store.Store, user *store.User, deleted bool) {
	t.Helper()
	parent := user.Version.Scalar
	next := *user
	next.Version = &metadata.Version{
		Scalar:    lamport.Scalar{PID: parent.PID, VID: parent.VID + 1},
		Region:    user.Version.Region,
		Parent:    &parent,
		Tombstone: deleted,
		Created:   time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC),
	}

	data, err := object.MarshalSystem(&next)
	require.NoError(t, err, "expected the user version to marshal")

	err = system.DB().Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(store.SystemUsers[:]).Put(keys.New(next.ID, &next.Version.Scalar), data)
	})
	require.NoError(t, err, "expected the user version to be written")
}

func TestDeletedUsers(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	live, err := system.CreateUser("reader", "secret")
	require.NoError(t, err, "expected the live user to be created")
	deleted, err := system.CreateUser("admin", "secret")
	require.NoError(t, err, "expected the user to be deleted to be created")

	writeUserVersion(t, system, deleted, true)

	t.Run("RetrieveByID", func(t *testing.T) {
		_, err := system.RetrieveUser(deleted.ID)
		require.ErrorIs(t, err, store.ErrUserNotFound, "expected a deleted user not to be retrieved by ID")

		user, err := system.RetrieveUser(live.ID)
		require.NoError(t, err, "expected a live user to be retrieved by ID")
		require.Equal(t, live.ID, user.ID, "expected the live user to be retrieved")
	})

	t.Run("FindByUsername", func(t *testing.T) {
		_, err := system.RetrieveUser("admin")
		require.ErrorIs(t, err, store.ErrUserNotFound, "expected a deleted username not to be found")

		user, err := system.RetrieveUser("reader")
		require.NoError(t, err, "expected a live username to be found")
		require.Equal(t, live.ID, user.ID, "expected the live username to find the live user")
	})

	t.Run("CountExcludesDeleted", func(t *testing.T) {
		count, err := system.CountUsers()
		require.NoError(t, err, "expected users to be counted")
		require.Equal(t, 1, count, "expected the count to exclude the deleted user")
	})
}

func TestCountUsersVersions(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	user, err := system.CreateUser("admin", "secret")
	require.NoError(t, err, "expected the user to be created")

	// A later live version of the same user is one user, not two.
	writeUserVersion(t, system, user, false)
	count, err := system.CountUsers()
	require.NoError(t, err, "expected users to be counted")
	require.Equal(t, 1, count, "expected a user with two live versions to be counted once")

	// A later tombstone deletes the user even though an earlier version is live.
	writeUserVersion(t, system, user, true)
	count, err = system.CountUsers()
	require.NoError(t, err, "expected users to be counted after deletion")
	require.Equal(t, 0, count, "expected a user whose latest version is a tombstone to be counted as deleted")
}
