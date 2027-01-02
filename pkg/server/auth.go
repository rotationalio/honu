package server

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/auth/token"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/server/handler"
	"go.rtnl.ai/honu/pkg/server/response"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// The reasons that a token is rejected. Each of them is a 401, and the client receives
// the same error for all of them, so that the reply does not say why a token failed.
var rejectionErrors = []error{
	errMissingToken,
	errors.ErrUserNotFound,
	token.ErrMalformed,
	token.ErrAlgorithm,
	token.ErrUnknownKey,
	token.ErrSignature,
	token.ErrKeyNotValid,
	token.ErrNotYetValid,
	token.ErrExpired,
}

// The scheme of the Authorization header that carries a token.
const bearerScheme = "Bearer"

// The reason of a request that has no token.
var errMissingToken = errors.New("the request has no bearer token")

// authenticated is middleware that requires a bearer token for the request. The token
// must verify with a signing key of the replica or of another replica, be valid now, and
// belong to a user that exists. A request without a valid token receives 401 with a
// WWW-Authenticate header, and its reply does not say why the token was rejected.
//
// A valid token must also have the audience that the path requires; see requiredAudience.
// A token with any other audience receives 403.
//
// The subject of the token is recorded for the access log of the request, including when
// the audience is refused.
func (s *Server) authenticated(next http.Handler) http.Handler {
	return handler.Func(func(w http.ResponseWriter, r *http.Request) error {
		claims, err := s.verifyToken(r)
		if err != nil {
			// Server errors are not rejections: they are returned as internal errors.
			if !isRejection(err) {
				return err
			}

			logger.Debug("request rejected: no valid bearer token", logger.Err(err))
			w.Header().Set("WWW-Authenticate", bearerScheme)
			return errors.ErrNotAuthenticated
		}

		if rec := response.Find(w); rec != nil {
			rec.SetSubject(claims.Subject)
		}

		if want := requiredAudience(r.URL.Path); claims.Audience != want {
			logger.Debug("request refused: token audience does not match the resource", slog.String("audience", claims.Audience), slog.String("required", want))
			return errors.ErrAccessDenied
		}

		next.ServeHTTP(w, r)
		return nil
	})
}

// Returns the audience that a token must have to use the path. The resources of a
// database under /v1/db/{db}/ require a database token for that database, which is
// matched by its canonical name. Every other path, including /v1/db and /v1/db/{db}
// and the routes of the replica, requires the management token of the replica. This
// matches the audience that the Go client sends for each path.
func requiredAudience(path string) string {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) > 3 && parts[0] == "v1" && parts[1] == "db" {
		if name := metadata.CanonicalName(parts[2]); name != metadata.SystemDatabase {
			return name
		}
	}
	return metadata.SystemDatabase
}

// Verifies the bearer token of the request and returns its claims. A token that is
// missing or rejected returns an error that isRejection reports, and a failure of the
// store returns any other error.
func (s *Server) verifyToken(r *http.Request) (claims token.Claims, err error) {
	compact, ok := bearer(r.Header.Get("Authorization"))
	if !ok {
		return claims, errMissingToken
	}

	lookup := func(id ulid.ULID) (*sign.Key, error) {
		key, err := s.dbs.System().RetrieveSigningKey(id)
		if errors.Is(err, store.ErrSigningKeyNotFound) {
			// Returning a nil key will cause a token.ErrUnknownKey error to be returned
			// ensure err is nil so the store.ErrSigningKeyNotFound error is not wrapped.
			return nil, nil
		}
		return key, err
	}

	if claims, err = token.Verify(lookup, compact, time.Now()); err != nil {
		return claims, err
	}

	var subject ulid.ULID
	if subject, err = ulid.Parse(claims.Subject); err != nil {
		return claims, token.ErrMalformed
	}

	// A user who has been deleted cannot use a token that was issued before it was.
	if _, err = s.dbs.System().RetrieveUser(subject); err != nil {
		if errors.Is(err, errors.ErrUserNotFound) {
			return claims, errors.ErrUserNotFound
		}
		return claims, err
	}
	return claims, nil
}

// Returns the token of an Authorization header that uses the Bearer scheme, which is
// case-insensitive. The header must have exactly one token after the scheme.
func bearer(header string) (string, bool) {
	scheme, value, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, bearerScheme) {
		return "", false
	}

	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, " \t") {
		return "", false
	}
	return value, true
}

// Reports whether the error is a rejection of the token of the request, rather than a
// failure of the server.
func isRejection(err error) bool {
	for _, reason := range rejectionErrors {
		if errors.Is(err, reason) {
			return true
		}
	}
	return false
}
