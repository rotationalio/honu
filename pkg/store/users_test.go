package store_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/auth/password"
	"go.rtnl.ai/honu/pkg/auth/users"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

func TestCreateUser(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	t.Run("StoresHashNotPassword", func(t *testing.T) {
		user, err := system.CreateUser(context.Background(), "admin", "correct horse battery")
		require.NoError(t, err, "expected a user with a username and password to be created")
		require.NotEqual(t, "correct horse battery", user.Password, "expected the plaintext password not to be stored")
		require.True(t, strings.HasPrefix(user.Password, "$argon2id$"), "expected the password to be stored as an argon2id hash, got %q", user.Password)

		ok, err := password.Verify("correct horse battery", user.Password)
		require.NoError(t, err, "expected the stored hash to verify without an error")
		require.True(t, ok, "expected the stored hash to match the password")
	})

	t.Run("MissingFields", func(t *testing.T) {
		_, err := system.CreateUser(context.Background(), "", "")
		var verrs errors.ValidationErrors
		require.ErrorAs(t, err, &verrs, "expected a user without a username or password to be rejected with validation errors")
		require.Len(t, verrs, 2, "expected every missing field to be reported in one error")
	})

	t.Run("DuplicateUsername", func(t *testing.T) {
		before, err := system.CountUsers()
		require.NoError(t, err, "expected users to be counted")

		_, err = system.CreateUser(context.Background(), "admin", "another password")
		require.ErrorIs(t, err, errors.ErrUniqueConflict, "expected a username that is taken to be rejected")

		after, err := system.CountUsers()
		require.NoError(t, err, "expected users to be counted")
		require.Equal(t, before, after, "expected the rejected user not to be written")

		_, err = system.CreateUser(context.Background(), "Admin", "quiet secret")
		require.NoError(t, err, "expected usernames to be compared exactly")
	})

	t.Run("NotSystemStore", func(t *testing.T) {
		require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "expected a database to be created for the test")
		db, err := dbs.Get("reef")
		require.NoError(t, err, "expected the database store to open")

		_, err = db.CreateUser(context.Background(), "admin", "quiet secret")
		require.ErrorIs(t, err, store.ErrNotSystem, "expected users to be refused on a database store")
	})
}

func TestRetrieveUser(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	created, err := system.CreateUser(context.Background(), "admin", "quiet secret")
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
		require.ErrorIs(t, err, errors.ErrUserNotFound, "expected an unknown ID to report that the user does not exist")

		_, err = system.RetrieveUser("nobody")
		require.ErrorIs(t, err, errors.ErrUserNotFound, "expected an unknown username to report that the user does not exist")
	})
}

func TestCountUsers(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	count, err := system.CountUsers()
	require.NoError(t, err, "expected users to be counted in a new system store")
	require.Equal(t, 0, count, "expected a new system store to have no users")

	for _, name := range []string{"admin", "reader"} {
		_, err = system.CreateUser(context.Background(), name, "quiet secret")
		require.NoError(t, err, "expected user %s to be created", name)
	}

	count, err = system.CountUsers()
	require.NoError(t, err, "expected users to be counted after creating them")
	require.Equal(t, 2, count, "expected the count to include every created user")
}

// Writes a new version of the user to the users collection of the system store, for
// tests that need a user with more than one version or a deleted user. The version is
// a tombstone when deleted is true, as deletion writes it.
func writeUserVersion(t *testing.T, system *store.Store, user *users.User, deleted bool) {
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

	require.NoError(t, system.PutUser(&next), "expected the user version to be written")
}

func TestDeletedUsers(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	live, err := system.CreateUser(context.Background(), "reader", "quiet secret")
	require.NoError(t, err, "expected the live user to be created")
	deleted, err := system.CreateUser(context.Background(), "admin", "quiet secret")
	require.NoError(t, err, "expected the user to be deleted to be created")

	writeUserVersion(t, system, deleted, true)

	t.Run("RetrieveByID", func(t *testing.T) {
		_, err := system.RetrieveUser(deleted.ID)
		require.ErrorIs(t, err, errors.ErrUserNotFound, "expected a deleted user not to be retrieved by ID")

		user, err := system.RetrieveUser(live.ID)
		require.NoError(t, err, "expected a live user to be retrieved by ID")
		require.Equal(t, live.ID, user.ID, "expected the live user to be retrieved")
	})

	t.Run("FindByUsername", func(t *testing.T) {
		_, err := system.RetrieveUser("admin")
		require.ErrorIs(t, err, errors.ErrUserNotFound, "expected a deleted username not to be found")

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

	user, err := system.CreateUser(context.Background(), "admin", "quiet secret")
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

// Returns a configuration for the registry in the directory with the admin user set up,
// and the replica identity of the PID.
func adminConfig(dir string, pid uint32, admin bool) config.Config {
	conf := databasesConfig(dir)
	conf.PID = pid
	if admin {
		conf.Auth = config.AuthConfig{AdminUsername: "admin", AdminPassword: "correct horse battery"}
	}
	return conf
}

// Opens the registry with the configuration. The caller must close it.
func openWith(t *testing.T, conf config.Config) *store.Databases {
	t.Helper()
	dbs, err := store.OpenDatabases(&conf)
	require.NoError(t, err, "expected the registry to open")
	return dbs
}

func TestBootstrapAdmin(t *testing.T) {
	t.Run("CreatesAdmin", func(t *testing.T) {
		dbs := openWith(t, adminConfig(filepath.Join(t.TempDir(), "data"), uint32(testPID), true))
		defer dbs.Close()

		admin, err := dbs.System().RetrieveUser(store.AdminUserID)
		require.NoError(t, err, "expected the admin user to be created with the fixed ID")
		require.Equal(t, "admin", admin.Username, "expected the admin to have the configured username")

		ok, err := password.Verify("correct horse battery", admin.Password)
		require.NoError(t, err, "expected the admin password hash to verify without an error")
		require.True(t, ok, "expected the admin to have the configured password")
	})

	t.Run("BootTwice", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		first := openWith(t, adminConfig(dir, uint32(testPID), true))
		require.NoError(t, first.Close(), "expected the registry to close")

		dbs := openWith(t, adminConfig(dir, uint32(testPID), true))
		defer dbs.Close()

		count, err := dbs.System().CountUsers()
		require.NoError(t, err, "expected users to be counted after a second boot")
		require.Equal(t, 1, count, "expected a second boot to leave one admin user")

		// The admin is not written again, so the users collection still has one record.
		var records int
		err = dbs.System().DB().View(func(tx *bbolt.Tx) error {
			return tx.Bucket(store.SystemUsers[:]).ForEach(func(k, v []byte) error {
				if v != nil {
					records++
				}
				return nil
			})
		})
		require.NoError(t, err, "expected the users collection to be read")
		require.Equal(t, 1, records, "expected a second boot not to write the admin again")
	})

	t.Run("NoAdminConfigured", func(t *testing.T) {
		dbs := openWith(t, adminConfig(filepath.Join(t.TempDir(), "data"), uint32(testPID), false))
		defer dbs.Close()

		_, err := dbs.System().RetrieveUser(store.AdminUserID)
		require.ErrorIs(t, err, errors.ErrUserNotFound, "expected no admin without the admin configuration")
	})

	t.Run("ExistingUsersPreventBootstrap", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		first := openWith(t, adminConfig(dir, uint32(testPID), false))
		_, err := first.System().CreateUser(context.Background(), "reader", "quiet secret")
		require.NoError(t, err, "expected a user to be created before the admin is configured")
		require.NoError(t, first.Close(), "expected the registry to close")

		dbs := openWith(t, adminConfig(dir, uint32(testPID), true))
		defer dbs.Close()

		_, err = dbs.System().RetrieveUser(store.AdminUserID)
		require.ErrorIs(t, err, errors.ErrUserNotFound, "expected no admin to be created when users already exist")

		count, err := dbs.System().CountUsers()
		require.NoError(t, err, "expected users to be counted")
		require.Equal(t, 1, count, "expected only the existing user to be counted")
	})

	t.Run("DeletedAdminNotRecreated", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		first := openWith(t, adminConfig(dir, uint32(testPID), true))
		admin, err := first.System().RetrieveUser(store.AdminUserID)
		require.NoError(t, err, "expected the admin to be created")
		writeUserVersion(t, first.System(), admin, true)
		require.NoError(t, first.Close(), "expected the registry to close")

		dbs := openWith(t, adminConfig(dir, uint32(testPID), true))
		defer dbs.Close()

		_, err = dbs.System().RetrieveUser(store.AdminUserID)
		require.ErrorIs(t, err, errors.ErrUserNotFound, "expected a deleted admin not to be created again on boot")
	})

	t.Run("SameIDOnEachReplica", func(t *testing.T) {
		// Two replicas that boot with the same configuration write the admin with the
		// same ID, so that anti-entropy sees one user rather than two.
		a := openWith(t, adminConfig(filepath.Join(t.TempDir(), "a"), uint32(testPID), true))
		defer a.Close()
		b := openWith(t, adminConfig(filepath.Join(t.TempDir(), "b"), uint32(testPID)+1, true))
		defer b.Close()

		adminA, err := a.System().RetrieveUser(store.AdminUserID)
		require.NoError(t, err, "expected the first replica to create the admin")
		adminB, err := b.System().RetrieveUser(store.AdminUserID)
		require.NoError(t, err, "expected the second replica to create the admin")
		require.Equal(t, adminA.ID, adminB.ID, "expected both replicas to use the same admin ID")
		require.Equal(t, adminA.Username, adminB.Username, "expected both replicas to use the same admin username")
	})
}

// The username index follows later versions of a user.
func TestUsernameIndex(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	dbs := openWith(t, adminConfig(dir, uint32(testPID), false))
	system := dbs.System()

	user, err := system.CreateUser(context.Background(), "reader", "quiet secret")
	require.NoError(t, err, "expected the user to be created")

	renamed := *user
	renamed.Username = "writer"
	writeUserVersion(t, system, &renamed, false)

	_, err = system.FindUser("reader")
	require.ErrorIs(t, err, errors.ErrUserNotFound, "expected the old username not to be found")

	require.NoError(t, dbs.Close(), "expected the registry to close")
	dbs = openWith(t, adminConfig(dir, uint32(testPID), false))
	defer dbs.Close()
	system = dbs.System()

	found, err := system.FindUser("writer")
	require.NoError(t, err, "expected the new username to be found after a restart")
	require.Equal(t, user.ID, found.ID, "expected the same user")

	writeUserVersion(t, system, found, true)
	reused, err := system.CreateUser(context.Background(), "writer", "quiet secret")
	require.NoError(t, err, "expected the username of a deleted user to be reused")

	found, err = system.FindUser("writer")
	require.NoError(t, err, "expected the new user to be found")
	require.Equal(t, reused.ID, found.ID, "expected the username to find the new user")

	_, err = system.FindUser("")
	require.ErrorIs(t, err, errors.ErrUserNotFound, "expected no user with an empty username")
}

func TestUsers(t *testing.T) {
	dbs := openDatabases(t, filepath.Join(t.TempDir(), "data"))
	system := dbs.System()

	found, err := system.Users()
	require.NoError(t, err, "expected users to be listed in a new system store")
	require.Empty(t, found, "expected a new system store to have no users")

	var ids []ulid.ULID
	for _, name := range []string{"ada", "babbage", "turing"} {
		user, err := system.CreateUser(context.Background(), name, "quiet secret")
		require.NoError(t, err, "expected user %s to be created", name)
		ids = append(ids, user.ID)
	}
	require.NoError(t, system.DeleteUser(ids[1]), "expected a user to be deleted")

	found, err = system.Users()
	require.NoError(t, err, "expected users to be listed")
	require.Len(t, found, 2, "expected the deleted user not to be listed")
	require.ElementsMatch(t, []ulid.ULID{ids[0], ids[2]}, []ulid.ULID{found[0].ID, found[1].ID}, "expected the live users to be listed")
	require.Negative(t, found[0].ID.Compare(found[1].ID), "expected the users to be in ID order")

	require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "expected a database to be created for the test")
	db, err := dbs.Get("reef")
	require.NoError(t, err, "expected the database store to open")

	_, err = db.Users()
	require.ErrorIs(t, err, store.ErrNotSystem, "expected users not to be listed from a database store")
	_, err = db.ChangePassword(context.Background(), ids[0], "quiet secret")
	require.ErrorIs(t, err, store.ErrNotSystem, "expected passwords not to change on a database store")
	require.ErrorIs(t, db.DeleteUser(ids[0]), store.ErrNotSystem, "expected users not to be deleted from a database store")
}

func TestCreateUserValidation(t *testing.T) {
	system := openDatabases(t, filepath.Join(t.TempDir(), "data")).System()

	_, err := system.CreateUser(context.Background(), "a b", "short")
	var verrs errors.ValidationErrors
	require.ErrorAs(t, err, &verrs, "expected an invalid username and password to be rejected with validation errors")
	require.Len(t, verrs, 2, "expected every invalid field to be reported in one error")
	require.ErrorIs(t, err, errors.ErrUsernameChar, "expected the reason that the username is invalid")
	require.ErrorIs(t, err, errors.ErrPasswordLength, "expected the reason that the password is invalid")

	count, err := system.CountUsers()
	require.NoError(t, err, "expected users to be counted")
	require.Zero(t, count, "expected the invalid user not to be written")
}

func TestChangePassword(t *testing.T) {
	system := openDatabases(t, filepath.Join(t.TempDir(), "data")).System()

	user, err := system.CreateUser(context.Background(), "ada", "quiet secret")
	require.NoError(t, err, "expected the user to be created")

	t.Run("Changes", func(t *testing.T) {
		changed, err := system.ChangePassword(context.Background(), user.ID, "louder secret")
		require.NoError(t, err, "expected the password to change")
		require.Equal(t, user.Version.Scalar, *changed.Version.Parent, "expected the new version to follow the old one")
		require.Equal(t, user.Created.UnixNano(), changed.Created.UnixNano(), "expected the created time to be kept")
		require.True(t, changed.Modified.After(user.Modified), "expected the modified time to advance")

		found, err := system.FindUser("ada")
		require.NoError(t, err, "expected the username index to find the user")
		for secret, valid := range map[string]bool{"louder secret": true, "quiet secret": false} {
			ok, err := password.Verify(secret, found.Password)
			require.NoError(t, err, "expected the stored hash to verify without an error")
			require.Equal(t, valid, ok, "expected only the new password to match")
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		_, err := system.ChangePassword(context.Background(), user.ID, "short")
		require.ErrorIs(t, err, errors.ErrPasswordLength, "expected a short password to be rejected")
	})

	t.Run("NotFound", func(t *testing.T) {
		_, err := system.ChangePassword(context.Background(), ulid.Make(), "louder secret")
		require.ErrorIs(t, err, errors.ErrUserNotFound, "expected an unknown user not to be found")
	})
}

func TestDeleteUser(t *testing.T) {
	system := openDatabases(t, filepath.Join(t.TempDir(), "data")).System()

	ada, err := system.CreateUser(context.Background(), "ada", "quiet secret")
	require.NoError(t, err, "expected the first user to be created")

	require.ErrorIs(t, system.DeleteUser(ada.ID), errors.ErrLastUser, "expected the only user not to be deleted")

	babbage, err := system.CreateUser(context.Background(), "babbage", "quiet secret")
	require.NoError(t, err, "expected the second user to be created")

	require.ErrorIs(t, system.DeleteUser(ulid.Make()), errors.ErrUserNotFound, "expected an unknown user not to be found")
	require.NoError(t, system.DeleteUser(ada.ID), "expected a user to be deleted when another remains")
	require.ErrorIs(t, system.DeleteUser(ada.ID), errors.ErrUserNotFound, "expected a deleted user not to be deleted again")
	require.ErrorIs(t, system.DeleteUser(babbage.ID), errors.ErrLastUser, "expected a deleted user not to count as another user")

	_, err = system.FindUser("ada")
	require.ErrorIs(t, err, errors.ErrUserNotFound, "expected the deleted user not to be found")

	_, err = system.CreateUser(context.Background(), "ada", "quiet secret")
	require.NoError(t, err, "expected the username of a deleted user to be given to another")
}

// The rules for users apply to the configured admin only when it is created.
func TestBootstrapInvalidAdmin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	conf := adminConfig(dir, uint32(testPID), true)
	conf.Auth.AdminPassword = "short"

	_, err := store.OpenDatabases(&conf)
	require.ErrorIs(t, err, errors.ErrPasswordLength, "expected a new replica not to create an admin with a short password")

	first := openWith(t, adminConfig(dir, uint32(testPID), true))
	require.NoError(t, first.Close(), "expected the registry to close")

	dbs := openWith(t, conf)
	require.NoError(t, dbs.Close(), "expected a replica with users to ignore the configured admin")
}

func TestReadOnlyUsers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first := openWith(t, adminConfig(dir, uint32(testPID), true))
	require.NoError(t, first.Close(), "expected the registry to close")

	conf := adminConfig(dir, uint32(testPID), true)
	conf.Store.ReadOnly = true
	dbs := openWith(t, conf)
	defer dbs.Close()

	_, err := dbs.System().ChangePassword(context.Background(), store.AdminUserID, "louder secret")
	require.ErrorIs(t, err, errors.ErrReadOnlyDB, "expected a read-only replica not to change passwords")
	require.ErrorIs(t, dbs.System().DeleteUser(store.AdminUserID), errors.ErrReadOnlyDB, "expected a read-only replica not to delete users")
}
