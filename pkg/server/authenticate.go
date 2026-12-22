package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/auth"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/auth/token"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/users"
)

// Authenticate issues a management token, with the honu audience, to a user who gives
// the correct username and password. See authenticate for the replies.
func (s *Server) Authenticate(w http.ResponseWriter, r *http.Request) (err error) {
	var req api.AuthenticateRequest
	if err = mime.Bind(w, r, &req); err != nil {
		return err
	}

	var user *users.User
	if user, err = s.verifyUser(r.Context(), req.Username, req.Password); err != nil {
		return err
	}
	return s.issue(w, r, user, metadata.SystemDatabase)
}

// AuthenticateDatabase issues a token for the database named in the path to a user who
// gives the correct username and password. The credentials are checked before the
// database is looked up, so that a client without credentials cannot tell which
// databases exist. The system database is not a database here, so it is not found.
// See authenticate for the replies.
func (s *Server) AuthenticateDatabase(w http.ResponseWriter, r *http.Request) (err error) {
	var req api.AuthenticateRequest
	if err = mime.Bind(w, r, &req); err != nil {
		return err
	}

	var user *users.User
	if user, err = s.verifyUser(r.Context(), req.Username, req.Password); err != nil {
		return err
	}

	// The database is looked up by its canonical name, and the audience is that name.
	// If the database doesn't exist an error is returned.
	if _, err = s.database(r); err != nil {
		return err
	}
	return s.issue(w, r, user, metadata.CanonicalName(r.PathValue("db")))
}

// verifyUser returns the user with the username if the secret is the user's password.
// An unknown or deleted username and a wrong password all return ErrInvalidCredentials.
// Every request is verified, even for an unknown username, so that the time taken does not
// reveal whether a username exists.
func (s *Server) verifyUser(ctx context.Context, username, secret string) (user *users.User, err error) {
	var phc string
	switch user, err = s.dbs.System().FindUser(username); {
	case err == nil:
		phc = user.Password
	case errors.Is(err, store.ErrUserNotFound):
		// An empty hash is verified against the unknown hash in package auth.
	default:
		return nil, err
	}

	var valid bool
	if valid, err = auth.Verify(ctx, secret, phc); err != nil {
		return nil, err
	}

	if user == nil || !valid {
		return nil, errors.ErrInvalidCredentials
	}
	return user, nil
}

// issue writes a token for the user with the audience. The token is valid from now for
// the token lifetime, and it is signed with the key of this replica that is valid now.
// The reply is 200 with the token and its expiry, and it is never cached.
func (s *Server) issue(w http.ResponseWriter, r *http.Request, user *users.User, audience string) (err error) {
	// Times are truncated to seconds, the precision of the claims, so that the expiry in
	// the reply is the expiry in the token.
	now := time.Now().UTC().Truncate(time.Second)

	var key *sign.Key
	if key, err = s.dbs.SigningKey(now); err != nil {
		return err
	}

	claims := token.Claims{
		Subject:   user.ID.String(),
		Issuer:    strconv.FormatUint(uint64(s.conf.PID), 10),
		Audience:  audience,
		IssuedAt:  now,
		NotBefore: now,
		ExpiresAt: now.Add(s.conf.Auth.GetTokenLifetime()),
	}

	var signed string
	if signed, err = token.Sign(key, claims); err != nil {
		return err
	}

	w.Header().Set("Cache-Control", "no-store")
	return render.Negotiate(r).Render(http.StatusOK, w, &api.AuthenticateReply{
		Token:   signed,
		Expires: claims.ExpiresAt,
	})
}
