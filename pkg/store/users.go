package store

import (
	"fmt"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/auth/users"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// AdminUserID is the fixed ID of the bootstrap admin user. Replicas that boot at the same
// time write the same object for the admin, rather than two users with the same username.
var AdminUserID = ulid.ULID([16]byte{0x00, 0x68, 0x6f, 0x6e, 0x75, 0x04, 0x61, 0x64, 0x6d, 0x69, 0x6e, 0x75, 0x73, 0x65, 0x72, 0x01})

// CreateUser stores a new user with the username and the argon2id hash of the password.
// The plaintext password is hashed before it is stored and is not kept. CreateUser is
// only valid on the system store, and ErrNotSystem is returned for any other store.
// ErrReadOnlyDB is returned if the replica is read-only. Usernames are unique and
// compared exactly: an IndexError wrapping ErrUniqueConflict is returned, and nothing is
// written, if a user already has the username.
func (s *Store) CreateUser(username, secret string) (user *users.User, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	if s.conf.ReadOnly {
		return nil, errors.ErrReadOnlyDB
	}

	var fields []*errors.FieldError
	if username == "" {
		fields = append(fields, errors.MissingField("username"))
	}

	if secret == "" {
		fields = append(fields, errors.MissingField("password"))
	}

	if len(fields) > 0 {
		return nil, errors.ValidationError(nil, fields...)
	}

	// Create the user, which creates the password hash.
	// Hashing is slow and uses a lot of memory, so it is done before the transaction.
	version := &metadata.Version{Scalar: s.pid.Next(nil), Region: s.region}
	if user, err = users.New(ulid.Make(), username, secret, version); err != nil {
		return nil, err
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemUsers[:])
	if bkt == nil {
		return nil, ErrNoUsers
	}

	if err = s.putUser(bkt, user); err != nil {
		return nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("could not commit user %s: %w", username, err)
	}
	return user, nil
}

// RetrieveUser returns the user identified by the argument: a ULID is the ID of the
// user and returns the latest version of it, and a string is the username of the user.
// ErrUserNotFound is returned if the user does not exist, and ErrNotSystem for any store
// but the system store.
func (s *Store) RetrieveUser[T ulid.ULID | string](identifier T) (user *users.User, err error) {
	switch v := any(identifier).(type) {
	case ulid.ULID:
		return s.retrieveUserByID(v)
	case string:
		return s.FindUser(v)
	default:
		// Unreachable: the constraint on T admits only the types in the switch.
		return nil, ErrUserNotFound
	}
}

// Returns the latest version of the user with the ID, or ErrUserNotFound.
func (s *Store) retrieveUserByID(id ulid.ULID) (user *users.User, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemUsers[:])
	if bkt == nil {
		return nil, ErrUserNotFound
	}

	return latestUser(bkt, id)
}

// FindUser returns the user with the username, which is found through the username
// index. Deleted users are not found. ErrUserNotFound is returned if no live user has
// the username, and ErrNotSystem for any store but the system store.
func (s *Store) FindUser(username string) (user *users.User, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemUsers[:])
	if bkt == nil {
		return nil, ErrUserNotFound
	}

	var ids []ulid.ULID
	if ids, err = s.recordCollection(bkt, SystemUsers).Lookup("username", username); err != nil {
		return nil, fmt.Errorf("could not look up user %s: %w", username, err)
	}

	if len(ids) == 0 {
		return nil, ErrUserNotFound
	}
	return latestUser(bkt, ids[0])
}

// CountUsers returns the number of live users, which excludes deleted users. Every user
// is scanned, since deletions are tombstones that stay in the users collection. The
// system store must be used.
func (s *Store) CountUsers() (count int, err error) {
	if !s.system {
		return 0, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return 0, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemUsers[:])
	if bkt == nil {
		return 0, nil
	}

	err = eachLatestUser(bkt, func(user *users.User) error {
		if !user.IsTombstone() {
			count++
		}
		return nil
	})
	return count, err
}

// bootstrapAdmin creates the admin user with the fixed AdminUserID when the users
// collection is empty, so that a fresh replica can be managed. It does nothing if any user
// record exists, including a tombstone: an admin that was deleted is not created again.
// It does nothing on a read-only replica, which cannot write.
func (s *Store) bootstrapAdmin(username, secret string) (err error) {
	if !s.system {
		return ErrNotSystem
	}

	if s.conf.ReadOnly {
		return nil
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemUsers[:])
	if bkt == nil {
		return ErrNoUsers
	}

	// The collection is not empty if it has any record, so there is nothing to bootstrap.
	if hasRecords(bkt) {
		return nil
	}

	// Create the user, which creates the password hash. Hashing is slow and uses a lot of
	// memory, and it runs while this transaction holds bbolt's single writer lock, so
	// other writes to the system store wait for it. That is acceptable here because the
	// bootstrap runs once, when the database opens and the collection is empty.
	var user *users.User
	version := &metadata.Version{Scalar: s.pid.Next(nil), Region: s.region}
	if user, err = users.New(AdminUserID, username, secret, version); err != nil {
		return err
	}

	if err = s.putUser(bkt, user); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("could not commit the admin user: %w", err)
	}
	return nil
}

//===========================================================================
// Helper functions
//===========================================================================

// Returns the latest version of the user with the ID in the users bucket, or
// ErrUserNotFound if there is none or the user was deleted.
func latestUser(bkt *bbolt.Bucket, id ulid.ULID) (user *users.User, err error) {
	key, data := latestVersion(bkt, id)
	if key == nil {
		return nil, ErrUserNotFound
	}

	user = &users.User{}
	if err = object.UnmarshalSystem(object.Object(data), user); err != nil {
		return nil, fmt.Errorf("could not decode user %s: %w", id, err)
	}

	// A deleted user keeps a tombstone as its latest version, which is not a user.
	if user.IsTombstone() {
		return nil, ErrUserNotFound
	}
	return user, nil
}

// Reports whether the bucket of a system collection has a version of any record. The
// nested buckets of its indexes, which have nil values, are not records.
func hasRecords(bkt *bbolt.Bucket) bool {
	cursor := bkt.Cursor()
	for k, v := cursor.First(); k != nil; k, v = cursor.Next() {
		if v != nil {
			return true
		}
	}
	return false
}

// Stores the user as a version in the users bucket and updates the indexes of the
// users collection.
func (s *Store) putUser(bkt *bbolt.Bucket, user *users.User) (err error) {
	_, err = s.recordCollection(bkt, SystemUsers).putRecord(userRecord{user}, false)
	return err
}

// Calls fn with the latest version of every user in the users bucket, in ID order. The
// latest version may be a tombstone, which fn must check for. If fn returns an error,
// the scan stops and returns it.
func eachLatestUser(bkt *bbolt.Bucket, fn func(*users.User) error) error {
	return eachLatest(bkt, func(id ulid.ULID, data []byte) error {
		user := &users.User{}
		if err := object.UnmarshalSystem(object.Object(data), user); err != nil {
			return fmt.Errorf("could not decode user %s: %w", id, err)
		}
		return fn(user)
	})
}
