// Package password hashes and verifies passwords with argon2id, storing each hash as a
// PHC string, such as $argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>. The parameters are
// stored with each hash, so they can be raised later without invalidating old hashes.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Params are the argon2id cost parameters used for new hashes. The defaults follow the
// second recommended option of RFC 9106: 64 MiB of memory, 3 passes, and 4 lanes.
type Params struct {
	Memory      uint32 // in KiB
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32 // in bytes
	KeyLength   uint32 // in bytes
}

// DefaultParams are the parameters used by Hash.
var DefaultParams = Params{
	Memory:      64 * 1024,
	Iterations:  3,
	Parallelism: 4,
	SaltLength:  16,
	KeyLength:   32,
}

// Hash returns the argon2id hash of the password with DefaultParams, as a PHC string
// with a new random salt.
func Hash(password string) (phc string, err error) {
	return hash(password, DefaultParams, nil)
}

// hash computes the hash with params. If salt is nil, a random salt of the length in
// params is generated.
func hash(password string, params Params, salt []byte) (string, error) {
	if salt == nil {
		salt = make([]byte, params.SaltLength)
		if _, err := rand.Read(salt); err != nil {
			return "", fmt.Errorf("could not generate password salt: %w", err)
		}
	}

	key := argon2.IDKey([]byte(password), salt, params.Iterations, params.Memory, params.Parallelism, params.KeyLength)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, params.Memory, params.Iterations, params.Parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// Verify reports whether the password matches the argon2id PHC string hash. The hash is
// compared in constant time. An error is returned if the hash cannot be parsed, so a
// malformed stored hash is not mistaken for a wrong password.
func Verify(password, phc string) (_ bool, err error) {
	var params Params
	var salt, key []byte
	if params, salt, key, err = parse(phc); err != nil {
		return false, err
	}

	computed := argon2.IDKey([]byte(password), salt, params.Iterations, params.Memory, params.Parallelism, uint32(len(key)))
	return subtle.ConstantTimeCompare(computed, key) == 1, nil
}

// parse splits a PHC string into its parameters, salt, and hash.
func parse(phc string) (params Params, salt, key []byte, err error) {
	// The string begins with a separator, so the first field is empty.
	parts := strings.Split(phc, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return params, nil, nil, ErrInvalidHash
	}

	var version int
	if _, err = fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return params, nil, nil, ErrInvalidHash
	}
	if version != argon2.Version {
		return params, nil, nil, ErrHashVersion
	}

	if _, err = fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &params.Memory, &params.Iterations, &params.Parallelism); err != nil {
		return params, nil, nil, ErrInvalidHash
	}
	if params.Memory == 0 || params.Iterations == 0 || params.Parallelism == 0 {
		return params, nil, nil, ErrHashParams
	}

	if salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil {
		return params, nil, nil, ErrInvalidHash
	}
	if key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil {
		return params, nil, nil, ErrInvalidHash
	}
	if len(key) == 0 {
		return params, nil, nil, ErrInvalidHash
	}

	return params, salt, key, nil
}
