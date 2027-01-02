package server

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// Returns the users of a list reply in the content type of the codec.
func decodeUsers(t *testing.T, codec codec, body io.Reader) (out []*api.User) {
	t.Helper()
	data, err := io.ReadAll(body)
	require.NoError(t, err, "could not read the list reply")

	switch codec.contentType {
	case mime.HONU:
		reader := bufio.NewReader(bytes.NewReader(data))
		for {
			user := &api.User{}
			if _, err = lani.ReadFrom(reader, user); errors.Is(err, io.EOF) {
				return out
			}
			require.NoError(t, err, "expected a lani frame of a user")
			out = append(out, user)
		}
	case mime.MSGPACK:
		var count uint32
		count, data, err = msgp.ReadArrayHeaderBytes(data)
		require.NoError(t, err, "expected a msgpack array")
		for range count {
			user := &api.User{}
			data, err = user.UnmarshalMsg(data)
			require.NoError(t, err, "expected a msgpack user")
			out = append(out, user)
		}
		return out
	default:
		codec.decode(t, bytes.NewReader(data), &out)
		return out
	}
}

func usernames(users []*api.User) (names []string) {
	for _, user := range users {
		names = append(names, user.Username)
	}
	return names
}

// Requires that the reply has neither the password nor a password hash, and returns the
// body so that it can be decoded.
func requireNoPassword(t *testing.T, rep *http.Response) *bytes.Reader {
	t.Helper()
	data, err := io.ReadAll(rep.Body)
	require.NoError(t, err, "could not read the reply")
	require.NotContains(t, string(data), "quiet secret", "expected no password in the reply")
	require.NotContains(t, string(data), "argon2", "expected no password hash in the reply")
	return bytes.NewReader(data)
}

// Exercises the user routes in every content type that they support. The steps run in
// order against one server per content type, because each step depends on the state
// that the steps before it leave behind. The server starts with the admin user.
func TestUsers(t *testing.T) {
	for _, codec := range codecs {
		t.Run(codec.name, func(t *testing.T) {
			srv, _ := newServer(t)
			serve(t, srv)
			c := &collectionsClient{srv: srv, codec: codec}
			credentials := &api.AuthenticateRequest{Username: "ada", Password: "quiet secret"}

			created := &api.User{}

			t.Run("Create", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, "/v1/users", &api.CreateUserRequest{Username: "ada", Password: "quiet secret"})
				c.requireStatus(t, rep, http.StatusCreated)
				require.NotEmpty(t, rep.Header.Get(headerETag), "expected the ETag of the created user")

				codec.decode(t, requireNoPassword(t, rep), created)
				require.Equal(t, "ada", created.Username, "expected the username of the request")
				require.False(t, created.ID.IsZero(), "expected the replica to set the ID")
				require.False(t, created.Created.IsZero(), "expected the creation time of the user")

				auth := postAuthenticate(t, srv, "/v1/authenticate", "application/json", credentials)
				require.Equal(t, http.StatusOK, auth.StatusCode, "expected the new user to authenticate")
			})

			t.Run("List", func(t *testing.T) {
				rep := c.do(t, http.MethodGet, "/v1/users", nil)
				c.requireStatus(t, rep, http.StatusOK)
				require.Equal(t, []string{"admin", "ada"}, usernames(decodeUsers(t, codec, requireNoPassword(t, rep))), "expected the users in ID order")
			})

			t.Run("Retrieve", func(t *testing.T) {
				for _, identifier := range []string{"ada", created.ID.String()} {
					rep := c.do(t, http.MethodGet, "/v1/users/"+identifier, nil)
					c.requireStatus(t, rep, http.StatusOK)
					etag := rep.Header.Get(headerETag)

					retrieved := &api.User{}
					codec.decode(t, requireNoPassword(t, rep), retrieved)
					require.Equal(t, created.ID, retrieved.ID, "expected the user to be retrieved by %s", identifier)
					requireNotModified(t, c.ifNoneMatch(t, http.MethodGet, "/v1/users/"+identifier, etag), etag)
				}
			})

			t.Run("Errors", func(t *testing.T) {
				invalid := errors.ValidationError(nil, errors.InvalidField("username", errors.ErrUsernameChar), errors.InvalidField("password", errors.ErrPasswordLength))
				missing := errors.ValidationError(nil, errors.MissingField("username"), errors.MissingField("password"))

				tests := []struct {
					name   string
					method string
					path   string
					body   any
					err    error
				}{
					{"create invalid", http.MethodPost, "/v1/users", &api.CreateUserRequest{Username: "a b", Password: "short"}, invalid},
					{"create empty", http.MethodPost, "/v1/users", &api.CreateUserRequest{}, missing},
					{"retrieve unknown name", http.MethodGet, "/v1/users/nobody", nil, errors.ErrUserNotFound},
					{"retrieve unknown ID", http.MethodGet, "/v1/users/" + ulid.Make().String(), nil, errors.ErrUserNotFound},
					{"delete unknown", http.MethodDelete, "/v1/users/nobody", nil, errors.ErrUserNotFound},
				}

				for _, tc := range tests {
					t.Run(tc.name, func(t *testing.T) {
						c.requireError(t, c.do(t, tc.method, tc.path, tc.body), tc.err)
					})
				}
			})

			t.Run("DuplicateUsername", func(t *testing.T) {
				rep := c.do(t, http.MethodPost, "/v1/users", &api.CreateUserRequest{Username: "ada", Password: "quiet secret"})
				c.requireStatus(t, rep, http.StatusConflict)
			})

			t.Run("ChangePassword", func(t *testing.T) {
				before := c.do(t, http.MethodGet, "/v1/users/ada", nil).Header.Get(headerETag)

				for _, identifier := range []string{"ada", created.ID.String()} {
					secret := "quiet secret for " + identifier
					rep := c.do(t, http.MethodPut, "/v1/users/"+identifier+"/password", &api.ChangePasswordRequest{Password: secret})
					c.requireStatus(t, rep, http.StatusOK)
					require.NotEqual(t, before, rep.Header.Get(headerETag), "expected the ETag of the new version")

					changed := &api.User{}
					codec.decode(t, requireNoPassword(t, rep), changed)
					require.Equal(t, created.ID, changed.ID, "expected the user whose password changed")
					require.True(t, changed.Modified.After(created.Modified), "expected the modified time to advance")

					old := postAuthenticate(t, srv, "/v1/authenticate", "application/json", credentials)
					require.Equal(t, http.StatusUnauthorized, old.StatusCode, "expected the old password not to authenticate")

					credentials = &api.AuthenticateRequest{Username: "ada", Password: secret}
					current := postAuthenticate(t, srv, "/v1/authenticate", "application/json", credentials)
					require.Equal(t, http.StatusOK, current.StatusCode, "expected the new password to authenticate")
				}

				short := errors.ValidationError(nil, errors.InvalidField("password", errors.ErrPasswordLength))
				missing := errors.ValidationError(nil, errors.MissingField("password"))
				c.requireError(t, c.do(t, http.MethodPut, "/v1/users/ada/password", &api.ChangePasswordRequest{Password: "short"}), short)
				c.requireError(t, c.do(t, http.MethodPut, "/v1/users/ada/password", &api.ChangePasswordRequest{}), missing)
				c.requireError(t, c.do(t, http.MethodPut, "/v1/users/nobody/password", &api.ChangePasswordRequest{Password: "quiet secret"}), errors.ErrUserNotFound)
			})

			t.Run("Delete", func(t *testing.T) {
				rep := c.do(t, http.MethodDelete, "/v1/users/ada", nil)
				c.requireStatus(t, rep, http.StatusNoContent)

				c.requireError(t, c.do(t, http.MethodGet, "/v1/users/ada", nil), errors.ErrUserNotFound)
				c.requireError(t, c.do(t, http.MethodDelete, "/v1/users/"+created.ID.String(), nil), errors.ErrUserNotFound)

				auth := postAuthenticate(t, srv, "/v1/authenticate", "application/json", credentials)
				require.Equal(t, http.StatusUnauthorized, auth.StatusCode, "expected a deleted user not to authenticate")

				c.requireError(t, c.do(t, http.MethodDelete, "/v1/users/"+store.AdminUserID.String(), nil), errors.ErrLastUser)
			})
		})
	}
}
