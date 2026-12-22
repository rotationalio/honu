package client_test

import (
	"context"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/mime"
)

// The admin user of the server that the credentials tests authenticate as.
const (
	adminUser     = "admin"
	adminPassword = "correct horse battery"
)

// A client whose DSN has the admin credentials authenticates with the replica in each
// format that the client can send, and a wrong password is rejected with a 401.
func TestCredentialsAgainstServer(t *testing.T) {
	srv := honutest.New(t, honutest.WithConfig(func(conf *config.Config) {
		conf.Auth = config.AuthConfig{AdminUsername: adminUser, AdminPassword: adminPassword}
	}))

	withCredentials := func(password string) string {
		t.Helper()
		u, err := url.Parse(srv.DSN)
		require.NoError(t, err, "could not parse the DSN of the server")
		u.User = url.UserPassword(adminUser, password)
		return u.String()
	}

	for _, format := range []mime.MIME{mime.HONU, mime.MSGPACK, mime.JSON} {
		t.Run("Format"+format.String(), func(t *testing.T) {
			c, err := client.New(withCredentials(adminPassword), client.WithFormat(format))
			require.NoError(t, err, "expected the client with the admin credentials to be created")

			_, err = c.ListDatabases(context.Background())
			require.NoError(t, err, "expected the databases to be listed with a management token")

			_, err = c.ListCollections(context.Background())
			require.NoError(t, err, "expected the collections to be listed with a database token")
		})
	}

	t.Run("WrongPassword", func(t *testing.T) {
		c, err := client.New(withCredentials("wrong password"))
		require.NoError(t, err, "expected the client to be created, since credentials are checked by the replica")

		_, err = c.ListCollections(context.Background())
		var serr *errors.StatusError
		require.ErrorAs(t, err, &serr, "expected the rejected credentials to be a status error")
		require.Equal(t, 401, serr.Code, "expected the replica to reject the password with a 401")
		require.Equal(t, errors.ErrInvalidCredentials.Message, serr.Message, "expected the replica's message for the credentials")
	})
}
