package users_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/auth/users"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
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

var _ index.Document = (*users.User)(nil)

func TestUserIndexKeys(t *testing.T) {
	// The times are fixed and in UTC so that they round trip through lani.
	user := &users.User{
		ID:       ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9"),
		Username: "admin",
		Password: "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA",
		Created:  time.Date(2026, 12, 21, 12, 0, 0, 5, time.UTC),
	}

	created, err := keys.TimeIndex(user.Created)
	require.NoError(t, err, "the created time must be in range")

	// The modified time is zero, so it is null.
	tests := []struct {
		field     string
		fieldType metadata.FieldType
		expected  []keys.Index
	}{
		{"id", metadata.ULIDField, []keys.Index{keys.ULIDIndex(user.ID)}},
		{"username", metadata.StringField, []keys.Index{keys.StringIndex("admin")}},
		{"created", metadata.TimeField, []keys.Index{created}},
		{"modified", metadata.TimeField, []keys.Index{}},
		{"password", metadata.StringField, []keys.Index{}},
		{"name", metadata.StringField, []keys.Index{}},
	}

	data, err := object.MarshalSystem(user)
	require.NoError(t, err, "the user must marshal as a system object")
	decoded := &users.User{}
	require.NoError(t, object.UnmarshalSystem(data, decoded), "the user must unmarshal from a system object")

	for _, tc := range tests {
		t.Run(tc.field, func(t *testing.T) {
			field := &metadata.Field{Name: tc.field, Type: tc.fieldType}

			indexes, err := user.IndexKeys(field)
			require.NoError(t, err, "the field must be indexable")
			require.Equal(t, tc.expected, indexes, "the keys must be those of the field's value")

			indexes, err = decoded.IndexKeys(field)
			require.NoError(t, err, "the decoded field must be indexable")
			require.Equal(t, tc.expected, indexes, "the keys must not change in a round trip")
		})
	}

	t.Run("type mismatch", func(t *testing.T) {
		_, err := user.IndexKeys(&metadata.Field{Name: "username", Type: metadata.ULIDField})
		require.ErrorIs(t, err, metadata.ErrValueType, "a username cannot be indexed as a ULID")
	})
}
