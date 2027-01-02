package api

import (
	"time"

	"go.rtnl.ai/honu/pkg/auth/users"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/ulid"
)

//go:generate msgp
//msgp:timezone utc
//msgp:replace ulid.ULID with:[16]byte

var (
	_ lani.Encodable = (*User)(nil)
	_ lani.Decodable = (*User)(nil)
	_ lani.Encodable = (*CreateUserRequest)(nil)
	_ lani.Decodable = (*CreateUserRequest)(nil)
	_ lani.Encodable = (*ChangePasswordRequest)(nil)
	_ lani.Decodable = (*ChangePasswordRequest)(nil)
)

//===========================================================================
// User
//===========================================================================

// User is an account that can authenticate to the replica, as the user routes reply with
// it. The password of a user is never sent, neither in plaintext nor as a hash.
type User struct {
	ID       ulid.ULID `json:"id" msg:"id"`
	Username string    `json:"username" msg:"username"`
	Created  time.Time `json:"created,omitzero" msg:"created,omitzero"`
	Modified time.Time `json:"modified,omitzero" msg:"modified,omitzero"`
}

// Size returns the number of bytes that Encode writes for the user.
func (u *User) Size() int {
	return 16 + sizeString(u.Username) + lani.SizeTime(u.Created) + lani.SizeTime(u.Modified)
}

// Encode the user as its ID, username, created time, and modified time.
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

	if m, err = e.EncodeTime(u.Created); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(u.Modified); err != nil {
		return n + m, err
	}
	return n + m, nil
}

// Decode the user in the order that Encode writes it.
func (u *User) Decode(d *lani.Decoder) (err error) {
	if u.ID, err = d.DecodeULID(); err != nil {
		return err
	}

	if u.Username, err = d.DecodeString(); err != nil {
		return err
	}

	if u.Created, err = d.DecodeTime(); err != nil {
		return err
	}

	u.Modified, err = d.DecodeTime()
	return err
}

//===========================================================================
// Create User
//===========================================================================

// CreateUserRequest is the body of a request to create a user.
type CreateUserRequest struct {
	Username string `json:"username" msg:"username"`
	Password string `json:"password" msg:"password"`
}

// Validate returns ValidationErrors that report a username or password that is missing
// or that a user cannot have (see users.User.Validate).
func (r *CreateUserRequest) Validate() error {
	return (&users.User{Username: r.Username}).Validate(r.Password)
}

// Size returns the number of bytes that Encode writes for the request.
func (r *CreateUserRequest) Size() int {
	return sizeString(r.Username) + sizeString(r.Password)
}

// Encode the request as its username and then its password.
func (r *CreateUserRequest) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeString(r.Username); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(r.Password); err != nil {
		return n + m, err
	}
	return n + m, nil
}

// Decode the request in the order that Encode writes it.
func (r *CreateUserRequest) Decode(d *lani.Decoder) (err error) {
	if r.Username, err = d.DecodeString(); err != nil {
		return err
	}

	r.Password, err = d.DecodeString()
	return err
}

//===========================================================================
// Change Password
//===========================================================================

// ChangePasswordRequest is the body of a request to change the password of a user, with
// the new password. The current password is not sent, since a client with a management
// token can change the password of any user.
type ChangePasswordRequest struct {
	Password string `json:"password" msg:"password"`
}

// Validate returns ValidationErrors if the new password is missing or cannot be set as a
// password.
func (r *ChangePasswordRequest) Validate() error {
	if r.Password == "" {
		return errors.ValidationError(nil, errors.MissingField("password"))
	}

	if err := users.ValidatePassword(r.Password); err != nil {
		return errors.ValidationError(nil, errors.InvalidField("password", err))
	}
	return nil
}

// Size returns the number of bytes that Encode writes for the request.
func (r *ChangePasswordRequest) Size() int {
	return sizeString(r.Password)
}

// Encode the request as the new password.
func (r *ChangePasswordRequest) Encode(e *lani.Encoder) (n int, err error) {
	return e.EncodeString(r.Password)
}

// Decode the request in the order that Encode writes it.
func (r *ChangePasswordRequest) Decode(d *lani.Decoder) (err error) {
	r.Password, err = d.DecodeString()
	return err
}
