package users

import (
	"context"
	"time"

	"go.rtnl.ai/honu/pkg/auth"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

// A User is an account that can authenticate to the replica. Users are stored as
// versioned system objects in the SystemUsers collection of the system database, in the
// same way as the database catalog, and are lani-encoded with object.MarshalSystem.
//
// Password is the argon2id hash of the user's password in PHC string format, never the
// plaintext password. Usernames are unique, which the store enforces with an index.
type User struct {
	ID       ulid.ULID
	Username string
	Password string
	Version  *metadata.Version
	Created  time.Time
	Modified time.Time
}

// New returns a new user with the username and the argon2id hash of the secret. If the
// ID is zero, a new ULID is generated. The version is set on the user, not copied, and
// its Created time is set to the creation time of the user, so the caller's version is
// changed. A nil version is replaced by a new version that has only the Created time.
//
// ValidationErrors are returned if the username or secret is not valid (see Validate).
// Hashing is limited (see auth.Hash), and ErrAuthBusy is returned if ctx is done before
// the secret can be hashed.
func New(ctx context.Context, id ulid.ULID, username, secret string, version *metadata.Version) (u *User, err error) {
	if id.IsZero() {
		id = ulid.Make()
	}

	u = &User{
		ID:       id,
		Username: username,
		Version:  version,
		Created:  time.Now(),
	}

	// Validate before hashing, which is slow.
	if err = u.Validate(secret); err != nil {
		return nil, err
	}

	// Align the timestamps
	u.Modified = u.Created
	if u.Version != nil {
		u.Version.Created = u.Created
	} else {
		u.Version = &metadata.Version{Created: u.Created}
	}

	// Create an argon2 hash of the password.
	if u.Password, err = auth.Hash(ctx, secret); err != nil {
		return nil, err
	}

	return u, nil
}

// IndexKeys returns the index keys of a field of the user, so that users can be
// indexed (see index.Document). The fields are "id", "username", "created", and
// "modified"; any other field is missing from the user and has no keys, including the
// password hash, which is never indexed. See metadata.RecordIndexKeys for null values
// and errors.
func (u *User) IndexKeys(field *metadata.Field) ([]keys.Index, error) {
	var values []any
	switch field.Name {
	case "id":
		values = []any{u.ID}
	case "username":
		values = []any{u.Username}
	case "created":
		values = []any{u.Created}
	case "modified":
		values = []any{u.Modified}
	}
	return metadata.RecordIndexKeys(field, values...)
}

// IsTombstone reports whether the latest version of the user is a tombstone, which is
// written when a user is deleted. A deleted user is not found and is not counted.
func (u *User) IsTombstone() bool {
	return u.Version != nil && u.Version.Tombstone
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
