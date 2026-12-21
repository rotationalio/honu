package users_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/honu/pkg/store/users"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

func TestUserLani(t *testing.T) {
	t.Run("RoundTrip", func(t *testing.T) {
		// The times are fixed and in UTC, since lani stores them at nanosecond precision
		// in UTC and the comparison must not depend on the clock.
		created := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		user := &users.User{
			ID:       ulid.Make(),
			Username: "admin",
			Password: "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA",
			Version: &metadata.Version{
				Scalar:  lamport.Scalar{PID: 7, VID: 3},
				Region:  region.GCP_US_EAST_1B,
				Created: created,
			},
			Created:  created,
			Modified: created,
		}

		data, err := object.MarshalSystem(user)
		require.NoError(t, err, "expected the user to be marshaled as a system object")

		decoded := &users.User{}
		require.NoError(t, object.UnmarshalSystem(data, decoded), "expected the user to unmarshal from a system object")
		require.Equal(t, user.ID, decoded.ID, "expected the ID to round trip")
		require.Equal(t, user.Username, decoded.Username, "expected the username to round trip")
		require.Equal(t, user.Password, decoded.Password, "expected the password hash to round trip")
		require.Equal(t, user.Version.Scalar, decoded.Version.Scalar, "expected the version to round trip")
		require.True(t, user.Created.Equal(decoded.Created), "expected the created time to round trip")
		require.True(t, user.Modified.Equal(decoded.Modified), "expected the modified time to round trip")
	})

	t.Run("NilVersion", func(t *testing.T) {
		// A nil version is encoded with a not nil bool and no struct.
		user := &users.User{ID: ulid.Make(), Username: "admin", Password: "hash"}
		data, err := object.MarshalSystem(user)
		require.NoError(t, err, "expected a user without a version to marshal")

		decoded := &users.User{}
		require.NoError(t, object.UnmarshalSystem(data, decoded), "expected a user without a version to unmarshal")
		require.Nil(t, decoded.Version, "expected a nil version to round trip as nil")
	})
}
