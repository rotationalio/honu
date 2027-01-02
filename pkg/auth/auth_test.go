package auth

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/auth/password"
	"go.rtnl.ai/honu/pkg/errors"
)

func TestVerify(t *testing.T) {
	phc, err := password.Hash("lovelace analytical engine")
	require.NoError(t, err, "expected the test password to hash")

	tests := []struct {
		name   string
		secret string
		phc    string
		valid  bool
	}{
		{"Correct", "lovelace analytical engine", phc, true},
		{"Wrong", "babbage", phc, false},
		{"Empty", "", phc, false},
		{"UnknownUserWrongSecret", "lovelace analytical engine", "", false},
		{"UnknownUserEmptySecret", "", "", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			valid, err := Verify(context.Background(), tc.secret, tc.phc)
			require.NoError(t, err, "expected a well-formed or empty hash to verify without an error")
			require.Equal(t, tc.valid, valid, "expected the secret to verify only against its own hash")
		})
	}

	t.Run("Malformed", func(t *testing.T) {
		_, err := Verify(context.Background(), "lovelace analytical engine", "hunter2")
		require.ErrorIs(t, err, password.ErrInvalidHash, "expected a hash that is not PHC to be reported")
	})
}

// Verifications are limited to the number of slots. A verification waits while every
// slot is taken and runs once one is given back.
func TestVerifyBounded(t *testing.T) {
	phc, err := password.Hash("lovelace analytical engine")
	require.NoError(t, err, "expected the test password to hash")

	for i := 0; i < cap(slots); i++ {
		slots <- struct{}{}
	}

	done := make(chan bool, 1)
	go func() {
		valid, _ := Verify(context.Background(), "lovelace analytical engine", phc)
		done <- valid
	}()

	select {
	case <-done:
		require.Fail(t, "expected a verification to wait while every slot is taken")
	case <-time.After(100 * time.Millisecond):
	}

	<-slots
	select {
	case valid := <-done:
		require.True(t, valid, "expected the waiting verification to run once a slot was free")
	case <-time.After(10 * time.Second):
		require.Fail(t, "expected the waiting verification to finish once a slot was free")
	}

	for i := 1; i < cap(slots); i++ {
		<-slots
	}
	require.Empty(t, slots, "expected every slot to be given back after the verifications")
}

// A caller that gives up while every slot is taken receives ErrAuthBusy and does not
// verify the secret, so the slots are not held by requests that no longer wait.
func TestVerifyCanceled(t *testing.T) {
	phc, err := password.Hash("lovelace analytical engine")
	require.NoError(t, err, "expected the test password to hash")

	for i := 0; i < cap(slots); i++ {
		slots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(slots); i++ {
			<-slots
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	valid, err := Verify(ctx, "lovelace analytical engine", phc)
	require.ErrorIs(t, err, errors.ErrAuthBusy, "expected a cancelled caller with no free slot to receive ErrAuthBusy")
	require.False(t, valid, "expected no verification to succeed without a slot")
	require.Len(t, slots, cap(slots), "expected the slots to be left as they were, since the caller never took one")
}

// Hash shares the slots of Verify, so that new passwords cannot exhaust memory either.
func TestHash(t *testing.T) {
	phc, err := Hash(context.Background(), "lovelace analytical engine")
	require.NoError(t, err, "expected the secret to hash")

	valid, err := password.Verify("lovelace analytical engine", phc)
	require.NoError(t, err, "expected the hash to verify without an error")
	require.True(t, valid, "expected the hash to be of the secret")
	require.Empty(t, slots, "expected the slot to be given back")

	for i := 0; i < cap(slots); i++ {
		slots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(slots); i++ {
			<-slots
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = Hash(ctx, "lovelace analytical engine")
	require.ErrorIs(t, err, errors.ErrAuthBusy, "expected a cancelled caller with no free slot to receive ErrAuthBusy")
}
