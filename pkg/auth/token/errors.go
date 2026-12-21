package token

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrMalformed   = errors.New("token is not a well-formed compact JWS with a valid header and claims")
	ErrAlgorithm   = errors.New("token or signing key does not use the ML-DSA-44 algorithm")
	ErrUnknownKey  = errors.New("token is signed with a key that is not known")
	ErrSignature   = errors.New("token signature does not verify")
	ErrKeyNotValid = errors.New("signing key was not valid when the token was issued")
	ErrNotYetValid = errors.New("token is not valid yet")
	ErrExpired     = errors.New("token has expired")
)
