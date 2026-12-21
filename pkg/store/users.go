package store

import (
	"fmt"
	"time"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/auth/password"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// A User is an account that can authenticate to the replica. Users are stored as
// versioned system objects in the SystemUsers collection of the system database, in the
// same way as the database catalog, and are lani-encoded with object.MarshalSystem.
//
// Password is the argon2id hash of the user's password in PHC string format, never the
// plaintext password. Usernames are not yet unique: the unique index that enforces it
// is tracked separately (see sc-42415).
type User struct {
	ID       ulid.ULID
	Username string
	Password string
	Version  *metadata.Version
	Created  time.Time
	Modified time.Time
}

// IsTombstone reports whether the latest version of the user is a tombstone, which is
// written when a user is deleted. A deleted user is not found and is not counted.
func (u *User) IsTombstone() bool {
	return u.Version != nil && u.Version.Tombstone
}

// CreateUser stores a new user with the username and the argon2id hash of the password.
// The plaintext password is hashed before it is stored and is not kept. CreateUser is
// only valid on the system store, and ErrNotSystem is returned for any other store.
// ErrReadOnlyDB is returned if the replica is read-only.
func (s *Store) CreateUser(username, secret string) (user *User, err error) {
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

	now := time.Now()
	user = &User{
		ID:       ulid.Make(),
		Username: username,
		Version: &metadata.Version{
			Scalar:  s.pid.Next(nil),
			Region:  s.region,
			Created: now,
		},
		Created:  now,
		Modified: now,
	}

	// Hashing is slow and uses a lot of memory, so it is done before the transaction.
	if user.Password, err = password.Hash(secret); err != nil {
		return nil, fmt.Errorf("could not hash the password of user %s: %w", username, err)
	}

	var data object.Object
	if data, err = object.MarshalSystem(user); err != nil {
		return nil, fmt.Errorf("could not marshal user %s: %w", username, err)
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	users := tx.Bucket(SystemUsers[:])
	if users == nil {
		return nil, ErrNoUsers
	}

	if err = users.Put(keys.New(user.ID, &user.Version.Scalar), data); err != nil {
		return nil, fmt.Errorf("could not store user %s: %w", username, err)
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
func (s *Store) RetrieveUser[T ulid.ULID | string](identifier T) (user *User, err error) {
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
func (s *Store) retrieveUserByID(id ulid.ULID) (user *User, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	users := tx.Bucket(SystemUsers[:])
	if users == nil {
		return nil, ErrUserNotFound
	}

	key, data := latestVersion(users, id)
	if key == nil {
		return nil, ErrUserNotFound
	}

	user = &User{}
	if err = object.UnmarshalSystem(object.Object(data), user); err != nil {
		return nil, fmt.Errorf("could not decode user %s: %w", id, err)
	}

	// A deleted user keeps a tombstone as its latest version, which is not a user.
	if user.IsTombstone() {
		return nil, ErrUserNotFound
	}
	return user, nil
}

// FindUser returns the user with the username. The users are scanned, so this is linear
// in the number of users until the username is indexed (see sc-42415). Deleted users are
// not found. ErrUserNotFound is returned if no live user has the username, and
// ErrNotSystem for any store but the system store.
func (s *Store) FindUser(username string) (user *User, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	users := tx.Bucket(SystemUsers[:])
	if users == nil {
		return nil, ErrUserNotFound
	}

	err = eachLatestUser(users, func(candidate *User) error {
		if candidate.IsTombstone() || candidate.Username != username {
			return nil
		}
		user = candidate
		return errStopScan
	})

	if err != nil && !errors.Is(err, errStopScan) {
		return nil, err
	}

	if user == nil {
		return nil, ErrUserNotFound
	}
	return user, nil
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

	users := tx.Bucket(SystemUsers[:])
	if users == nil {
		return 0, nil
	}

	err = eachLatestUser(users, func(user *User) error {
		if !user.IsTombstone() {
			count++
		}
		return nil
	})
	return count, err
}

// Calls fn with the latest version of every user in the users bucket, in ID order.
// Versions of a user are adjacent and ordered by version, so the last version seen for
// an ID is the latest. The latest version may be a tombstone, which fn must check for.
// If fn returns an error, the scan stops and returns it.
func eachLatestUser(users *bbolt.Bucket, fn func(*User) error) error {
	var pending []byte
	var pendingID ulid.ULID

	flush := func() error {
		if pending == nil {
			return nil
		}

		user := &User{}
		if err := object.UnmarshalSystem(object.Object(pending), user); err != nil {
			return fmt.Errorf("could not decode user %s: %w", pendingID, err)
		}

		pending = nil
		return fn(user)
	}

	err := users.ForEach(func(k, v []byte) error {
		if v == nil || keys.Key(k).Check() != nil {
			return nil
		}

		oid := keys.Key(k).ObjectID()
		if pending != nil && oid != pendingID {
			if err := flush(); err != nil {
				return err
			}
		}

		pendingID = oid
		pending = v
		return nil
	})

	if err != nil {
		return err
	}
	return flush()
}

//===========================================================================
// Lani Encoding
//===========================================================================

var (
	_ lani.Encodable = (*User)(nil)
	_ lani.Decodable = (*User)(nil)
)

func (u *User) Size() (s int) {
	// ID (ULID), Username, and Password
	s = 16 + lani.SizeUvarint(uint64(len(u.Username))) + len(u.Username)
	s += lani.SizeUvarint(uint64(len(u.Password))) + len(u.Password)

	// The version is nil-able and is encoded with a not nil bool followed by the struct.
	s += 1
	if u.Version != nil {
		s += u.Version.Size()
	}

	s += lani.SizeTime(u.Created)
	s += lani.SizeTime(u.Modified)
	return s
}

func (u *User) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(u.ID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(u.Username); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(u.Password); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(u.Version); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(u.Created); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(u.Modified); err != nil {
		return n + m, err
	}
	n += m
	return n, nil
}

func (u *User) Decode(d *lani.Decoder) (err error) {
	u.Version = &metadata.Version{}

	if u.ID, err = d.DecodeULID(); err != nil {
		return err
	}

	if u.Username, err = d.DecodeString(); err != nil {
		return err
	}

	if u.Password, err = d.DecodeString(); err != nil {
		return err
	}

	var isNil bool
	if isNil, err = d.DecodeStruct(u.Version); err != nil {
		return err
	} else if isNil {
		u.Version = nil
	}

	if u.Created, err = d.DecodeTime(); err != nil {
		return err
	}

	if u.Modified, err = d.DecodeTime(); err != nil {
		return err
	}
	return nil
}
