package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/auth/token"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

const (
	adminPassword = "correct horse battery"
	userPassword  = "lovelace analytical engine"
)

// Starts a server with an admin user and a user named ada, and returns the server and
// the ID of the user.
func newAuthServer(t *testing.T) (*Server, ulid.ULID) {
	t.Helper()
	srv, _ := newServer(t, func(conf *config.Config) {
		conf.Auth = config.AuthConfig{AdminUsername: "admin", AdminPassword: adminPassword}
	})
	serve(t, srv)

	ada, err := srv.dbs.System().CreateUser(context.Background(), "ada", userPassword)
	require.NoError(t, err, "expected the user ada to be created")
	return srv, ada.ID
}

// Posts an authentication request with the body and content type to the path.
func postAuthenticate(t *testing.T, srv *Server, path, contentType string, body any) *http.Response {
	t.Helper()
	var data []byte
	switch v := body.(type) {
	case []byte:
		data = v
	default:
		var err error
		data, err = json.Marshal(body)
		require.NoError(t, err, "could not marshal the request body")
	}

	req, err := http.NewRequest(http.MethodPost, srv.URL()+path, bytes.NewReader(data))
	require.NoError(t, err, "could not create the authenticate request")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", mime.JSON.ContentType())

	rep, err := http.DefaultClient.Do(req)
	require.NoError(t, err, "expected the authenticate request to be sent")
	t.Cleanup(func() { rep.Body.Close() })
	return rep
}

// Returns the error message in a JSON error reply.
func replyError(t *testing.T, body io.Reader) string {
	t.Helper()
	var reply api.Reply
	require.NoError(t, json.NewDecoder(body).Decode(&reply), "expected the body to be a JSON reply")
	return reply.Error
}

// Verifies a token with the public keys of the replica, the way a client would check it.
func verifyToken(t *testing.T, srv *Server, compact string, now time.Time) token.Claims {
	t.Helper()
	list, err := srv.dbs.System().SigningKeys()
	require.NoError(t, err, "expected the signing keys to be listed")

	lookup := func(id ulid.ULID) (*sign.Key, error) {
		for _, key := range list {
			if key.ID == id {
				return key, nil
			}
		}
		return nil, nil
	}

	claims, err := token.Verify(lookup, compact, now)
	require.NoError(t, err, "expected the issued token to verify with the replica's keys")
	return claims
}

// A user who gives the right password receives a token for the audience, which verifies
// with the replica's keys and carries the user's ID and the replica as its issuer.
func TestAuthenticate(t *testing.T) {
	srv, adaID := newAuthServer(t)

	tests := []struct {
		name     string
		path     string
		username string
		password string
		audience string
		subject  ulid.ULID
	}{
		{"ManagementAdmin", "/v1/authenticate", "admin", adminPassword, metadata.SystemDatabase, store.AdminUserID},
		{"ManagementUser", "/v1/authenticate", "ada", userPassword, metadata.SystemDatabase, adaID},
		{"DatabaseUser", "/v1/db/" + testDatabase + "/authenticate", "ada", userPassword, testDatabase, adaID},
		{"DatabaseCanonicalName", "/v1/db/Reef/authenticate", "ada", userPassword, testDatabase, adaID},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := time.Now()
			rep := postAuthenticate(t, srv, tc.path, mime.JSON.ContentType(), map[string]string{"username": tc.username, "password": tc.password})
			require.Equal(t, http.StatusOK, rep.StatusCode, "expected the correct password to receive a token")
			require.Equal(t, "no-store", rep.Header.Get("Cache-Control"), "expected the token reply not to be cached")

			var reply api.AuthenticateReply
			require.NoError(t, json.NewDecoder(rep.Body).Decode(&reply), "expected the reply to be an authentication reply")

			claims := verifyToken(t, srv, reply.Token, time.Now())
			require.Equal(t, tc.audience, claims.Audience, "expected the token to be for the audience of the path")
			require.Equal(t, tc.subject.String(), claims.Subject, "expected the token to belong to the user")
			require.Equal(t, "8", claims.Issuer, "expected the token to be issued by the replica")
			require.Equal(t, reply.Expires.Unix(), claims.ExpiresAt.Unix(), "expected the reply to carry the expiry of the token")
			require.WithinDuration(t, before.Add(config.DefaultTokenLifetime), claims.ExpiresAt, 5*time.Second, "expected the token to last for the default lifetime")
		})
	}
}

// A request that does not get a token receives the status and message of its reason. An
// unknown username and a wrong password receive the same reply, so that the reply does
// not reveal which usernames exist.
func TestAuthenticateRejects(t *testing.T) {
	srv, _ := newAuthServer(t)

	tests := []struct {
		name        string
		path        string
		contentType string
		body        any
		status      int
		message     string
	}{
		{"WrongPassword", "/v1/authenticate", mime.JSON.ContentType(), map[string]string{"username": "ada", "password": "wrong"}, http.StatusUnauthorized, errors.ErrInvalidCredentials.Message},
		{"UnknownUser", "/v1/authenticate", mime.JSON.ContentType(), map[string]string{"username": "grace", "password": userPassword}, http.StatusUnauthorized, errors.ErrInvalidCredentials.Message},
		{"EmptyUsername", "/v1/authenticate", mime.JSON.ContentType(), map[string]string{"username": "", "password": userPassword}, http.StatusUnauthorized, errors.ErrInvalidCredentials.Message},
		{"WrongPasswordUnknownDatabase", "/v1/db/lagoon/authenticate", mime.JSON.ContentType(), map[string]string{"username": "ada", "password": "wrong"}, http.StatusUnauthorized, errors.ErrInvalidCredentials.Message},
		{"UnknownDatabase", "/v1/db/lagoon/authenticate", mime.JSON.ContentType(), map[string]string{"username": "ada", "password": userPassword}, http.StatusNotFound, errors.ErrDatabaseNotFound.Message},
		{"SystemDatabaseIsNotADatabase", "/v1/db/honu/authenticate", mime.JSON.ContentType(), map[string]string{"username": "admin", "password": adminPassword}, http.StatusNotFound, errors.ErrDatabaseNotFound.Message},
		{"UnsupportedContentType", "/v1/authenticate", mime.TEXT.ContentType(), map[string]string{"username": "ada", "password": userPassword}, http.StatusUnsupportedMediaType, ""},
		{"MissingContentType", "/v1/authenticate", "", map[string]string{"username": "ada", "password": userPassword}, http.StatusUnsupportedMediaType, ""},
		{"MalformedBody", "/v1/authenticate", mime.JSON.ContentType(), []byte("{not json"), http.StatusBadRequest, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := postAuthenticate(t, srv, tc.path, tc.contentType, tc.body)
			require.Equal(t, tc.status, rep.StatusCode, "expected the request to be rejected with the status of its reason")
			if tc.message != "" {
				require.Equal(t, tc.message, replyError(t, rep.Body), "expected the reply to carry the message of the reason")
			}
		})
	}
}

// A client that sends and accepts lani authenticates with lani bodies: the request is a
// lani frame, and the token is a lani reply that decodes to the token and its expiry.
func TestAuthenticateLani(t *testing.T) {
	srv, adaID := newAuthServer(t)

	data, err := lani.Marshal(&api.AuthenticateRequest{Username: "ada", Password: userPassword})
	require.NoError(t, err, "expected the request to encode as lani")

	req, err := http.NewRequest(http.MethodPost, srv.URL()+"/v1/authenticate", bytes.NewReader(data))
	require.NoError(t, err, "could not create the request")
	req.Header.Set("Content-Type", mime.HONU.ContentType())
	req.Header.Set("Accept", mime.HONU.ContentType())

	rep, err := http.DefaultClient.Do(req)
	require.NoError(t, err, "expected the request to be sent")
	defer rep.Body.Close()
	require.Equal(t, http.StatusOK, rep.StatusCode, "expected a lani request with the correct password to receive a token")
	require.Equal(t, mime.HONU.ContentType(), rep.Header.Get("Content-Type"), "expected the reply to be lani")

	body, err := io.ReadAll(rep.Body)
	require.NoError(t, err, "expected the reply body to be read")

	var reply api.AuthenticateReply
	require.NoError(t, lani.Unmarshal(body, &reply), "expected the reply to decode as lani")

	claims := verifyToken(t, srv, reply.Token, time.Now())
	require.Equal(t, adaID.String(), claims.Subject, "expected the token to belong to the user")
	require.Equal(t, reply.Expires.Unix(), claims.ExpiresAt.Unix(), "expected the lani reply to carry the expiry of the token")
}
