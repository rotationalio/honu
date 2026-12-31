package api

import (
	"time"

	"go.rtnl.ai/honu/pkg/lani"
)

//go:generate msgp
//msgp:timezone utc

var (
	_ lani.Encodable = (*AuthenticateRequest)(nil)
	_ lani.Decodable = (*AuthenticateRequest)(nil)
	_ lani.Encodable = (*AuthenticateReply)(nil)
	_ lani.Decodable = (*AuthenticateReply)(nil)
)

//===========================================================================
// Authenticate
//===========================================================================

// AuthenticateRequest is the body of a request for a token, with the username of a user
// and the password that the user authenticates with. It is sent as JSON, MessagePack, or
// lani.
type AuthenticateRequest struct {
	Username string `json:"username" msg:"username"`
	Password string `json:"password" msg:"password"`
}

// Size returns the number of bytes that Encode writes for the request.
func (r *AuthenticateRequest) Size() int {
	return sizeString(r.Username) + sizeString(r.Password)
}

// Encode the request as its username and then its password.
func (r *AuthenticateRequest) Encode(e *lani.Encoder) (n int, err error) {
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
func (r *AuthenticateRequest) Decode(d *lani.Decoder) (err error) {
	if r.Username, err = d.DecodeString(); err != nil {
		return err
	}

	r.Password, err = d.DecodeString()
	return err
}

// AuthenticateReply is the token issued for a user that authenticated. The token is a
// compact signed token, and Expires is when it stops being accepted.
type AuthenticateReply struct {
	Token   string    `json:"token" msg:"token"`
	Expires time.Time `json:"expires" msg:"expires"`
}

// Size returns the number of bytes that Encode writes for the reply.
func (r *AuthenticateReply) Size() int {
	return sizeString(r.Token) + lani.SizeTime(r.Expires)
}

// Encode the reply as its token and then its expiry time.
func (r *AuthenticateReply) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeString(r.Token); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(r.Expires); err != nil {
		return n + m, err
	}
	return n + m, nil
}

// Decode the reply in the order that Encode writes it.
func (r *AuthenticateReply) Decode(d *lani.Decoder) (err error) {
	if r.Token, err = d.DecodeString(); err != nil {
		return err
	}

	r.Expires, err = d.DecodeTime()
	return err
}
