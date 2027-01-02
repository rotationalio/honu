package client_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
)

// Returns the usernames of the users.
func listedUsernames(users []*api.User) []string {
	names := make([]string, 0, len(users))
	for _, user := range users {
		names = append(names, user.Username)
	}
	return names
}

// A user is created, listed, retrieved, given a new password, and deleted.
func (s *clientSuite) TestUsers() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		created, err := cli.CreateUser(ctx, &api.CreateUserRequest{Username: "ada", Password: "quiet secret"})
		require.NoError(err, "could not create a user")
		require.Equal("ada", created.Username, "expected the username of the request")
		require.False(created.ID.IsZero(), "expected the ID of the user")

		list, err := cli.ListUsers(ctx)
		require.NoError(err, "could not list the users")
		require.Equal([]string{honutest.AdminUsername, "ada"}, listedUsernames(list), "expected the users in ID order")

		for _, identifier := range []string{"ada", created.ID.String()} {
			retrieved, err := cli.RetrieveUser(ctx, identifier)
			require.NoError(err, "could not retrieve the user")
			require.Equal(created.ID, retrieved.ID, "expected the user to be retrieved by %s", identifier)
		}

		changed, err := cli.ChangePassword(ctx, "ada", "louder secret")
		require.NoError(err, "could not change the password")
		require.Equal(created.ID, changed.ID, "expected the user whose password changed")

		_, err = cli.CreateUser(ctx, &api.CreateUserRequest{Username: "ada", Password: "quiet secret"})
		serr := &errors.StatusError{}
		require.True(errors.As(err, &serr), "expected a taken username to fail with a status error")
		require.Equal(409, serr.Code, "expected a conflict")

		_, err = cli.CreateUser(ctx, &api.CreateUserRequest{Username: "a b", Password: "short"})
		require.True(errors.As(err, &serr), "expected an invalid user to fail with a status error")
		require.Len(serr.Fields, 2, "expected every invalid field to be reported")

		require.NoError(cli.DeleteUser(ctx, "ada"), "could not delete the user")
		_, err = cli.RetrieveUser(ctx, "ada")
		requireStatusError(s.T(), err, errors.ErrUserNotFound)
		requireStatusError(s.T(), cli.DeleteUser(ctx, honutest.AdminUsername), errors.ErrLastUser)
	})
}

// A client that changes the password of its own user authenticates with the new one, and
// a client that changes the password of another user keeps its own.
func TestChangeOwnPassword(t *testing.T) {
	// Tokens that live for less than the refresh window of the client are replaced
	// before every request, so each request authenticates with the password.
	srv := honutest.New(t, honutest.WithConfig(func(conf *config.Config) {
		conf.Auth.TokenLifetime = 30 * time.Second
	}))

	ctx := context.Background()
	admin := srv.Client(t)

	_, err := admin.CreateUser(ctx, &api.CreateUserRequest{Username: "ada", Password: "quiet secret"})
	require.NoError(t, err, "expected the user to be created")

	u, err := url.Parse(srv.DSN)
	require.NoError(t, err, "could not parse the DSN of the server")
	u.User = url.UserPassword("ada", "quiet secret")

	ada, err := client.New(u.String())
	require.NoError(t, err, "expected the client of the user to be created")
	stale, err := client.New(u.String())
	require.NoError(t, err, "expected a second client of the user to be created")

	_, err = ada.ChangePassword(ctx, "ada", "louder secret")
	require.NoError(t, err, "expected the user to change its own password")

	_, err = ada.ListUsers(ctx)
	require.NoError(t, err, "expected the client to authenticate with the new password")

	_, err = stale.ListUsers(ctx)
	requireStatusError(t, err, errors.ErrInvalidCredentials)

	_, err = ada.ChangePassword(ctx, honutest.AdminUsername, "another secret")
	require.NoError(t, err, "expected the password of another user to change")

	_, err = ada.ListUsers(ctx)
	require.NoError(t, err, "expected the client to keep its own password")
}
