package password

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrInvalidHash = errors.New("password hash is not an argon2id hash in PHC string format")
	ErrHashVersion = errors.New("password hash uses an unsupported argon2 version")
	ErrHashParams  = errors.New("password hash has invalid argon2 parameters")
)
