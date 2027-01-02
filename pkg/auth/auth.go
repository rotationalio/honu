// Package auth hashes and verifies the passwords of users. Argon2id is memory hard, so
// hashing or verifying a password takes a lot of memory and CPU, and the number that a
// process runs at once is limited so that a flood of requests cannot exhaust either. The
// limit is process-wide, so it is held here rather than by any one server.
package auth

import (
	"context"
	"runtime"
	"sync"

	"go.rtnl.ai/honu/pkg/auth/password"
	"go.rtnl.ai/honu/pkg/errors"
)

// Hash returns the argon2id hash of the secret, as password.Hash does. It waits for a
// free slot as Verify does, and returns ErrAuthBusy if ctx is done first.
func Hash(ctx context.Context, secret string) (phc string, err error) {
	var release func()
	if release, err = acquire(ctx); err != nil {
		return "", err
	}
	defer release()
	return password.Hash(secret)
}

// Verify reports whether the secret is the password that the PHC hash was made from. If
// phc is empty, which is the case for an unknown user, the secret is checked against the
// unknown hash instead, so that the result is always false and the time taken is the
// same. A malformed hash returns an error, as password.Verify does.
//
// Verify waits for a free slot, which limits the hashes and verifications in flight to
// GOMAXPROCS for the process. If ctx is done before a slot is free, it returns
// ErrAuthBusy without verifying the secret, so that a caller that gives up does not wait
// for a slot.
func Verify(ctx context.Context, secret, phc string) (_ bool, err error) {
	var release func()
	if release, err = acquire(ctx); err != nil {
		return false, err
	}
	defer release()

	if phc == "" {
		phc = unknownHash()
	}
	return password.Verify(secret, phc)
}

// slots holds one token for each password hash or verification that may run at once. Each
// takes a slot before it starts and gives it back when it finishes.
var slots = make(chan struct{}, runtime.GOMAXPROCS(0))

// Takes a slot and returns the function that gives it back, or returns ErrAuthBusy if
// ctx is done before a slot is free.
func acquire(ctx context.Context) (release func(), err error) {
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, errors.ErrAuthBusy
	}
}

// unknownHash is the hash that a verification without a stored hash is checked against.
// It is the hash of a password that no user has, computed once with the default
// parameters, so that a request for an unknown user takes as long as one for a known
// user and the reply does not reveal which usernames exist.
var unknownHash = sync.OnceValue(func() string {
	phc, err := password.Hash("honu: no user has this password")
	if err != nil {
		// Hashing with the default parameters does not fail for a fixed password.
		panic(err)
	}
	return phc
})
