package sign

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrSeedSize        = errors.New("signing key seed must be exactly 32 bytes")
	ErrSeedPermissions = errors.New("signing key seed file must not be readable by group or others")
	ErrSeedMismatch    = errors.New("signing key seed does not produce the public key of the key record")
	ErrMissingSeed     = errors.New("signing key has not read a seed file")
)
