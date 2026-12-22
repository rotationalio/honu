// Package passwordtest makes password hashing cheap for test binaries. A test server
// creates an admin user, and each user that a test creates is hashed, so the default
// argon2id cost would dominate the run time of the tests.
//
// Import it with a blank identifier from test code only. Its init sets
// password.DefaultParams for the whole binary, so no production binary should import it.
// Hashes record their own parameters, so hashes made here verify with the defaults too.
package passwordtest

import "go.rtnl.ai/honu/pkg/auth/password"

func init() {
	// argon2id requires at least 8 KiB of memory per lane.
	password.DefaultParams = password.Params{
		Memory:      8,
		Iterations:  1,
		Parallelism: 1,
		SaltLength:  16,
		KeyLength:   32,
	}
}
