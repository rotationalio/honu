package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	api "go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/auth/token"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// Returns claims for the admin user that are valid now, for the audience.
func adminClaims(audience string) token.Claims {
	now := time.Now().UTC().Truncate(time.Second)
	return token.Claims{
		Subject:   store.AdminUserID.String(),
		Issuer:    "8",
		Audience:  audience,
		IssuedAt:  now,
		NotBefore: now,
		ExpiresAt: now.Add(time.Hour),
	}
}

// Signs the claims with the signing key of the test server that is valid now.
func signClaims(t *testing.T, srv *Server, claims token.Claims) string {
	t.Helper()
	key, err := srv.dbs.SigningKey(time.Now().UTC().Truncate(time.Second))
	require.NoError(t, err, "expected the test server to have a signing key")

	compact, err := token.Sign(key, claims)
	require.NoError(t, err, "expected the token to be signed")
	return compact
}

// A request to a route that needs a token is served with a valid token of the admin user.
// Every other request is rejected with the same 401 reply and the Bearer challenge, so
// that the reply does not reveal why the token was rejected.
func TestAuthenticatedRoutes(t *testing.T) {
	srv, _ := newServer(t)
	srv.SetStatus(true, true)

	// A token signed by a key that the replica does not hold.
	stranger, err := sign.Generate(uint32(srv.conf.PID), time.Now(), time.Hour, nil)
	require.NoError(t, err, "expected a key that the replica does not hold to be generated")
	unknownKey, err := token.Sign(stranger, adminClaims(testDatabase))
	require.NoError(t, err, "expected the token of the unknown key to be signed")

	valid := signClaims(t, srv, adminClaims(testDatabase))

	// A character in the middle of the signature is changed. The last character of an
	// unpadded base64 signature holds padding bits that do not change the signature.
	mid := len(valid) / 2
	tampered := valid[:mid] + flip(valid[mid]) + valid[mid+1:]

	unknownUser := adminClaims(testDatabase)
	unknownUser.Subject = ulid.Make().String()

	expired := adminClaims(testDatabase)
	expired.IssuedAt = expired.IssuedAt.Add(-2 * time.Hour)
	expired.NotBefore = expired.IssuedAt
	expired.ExpiresAt = expired.IssuedAt.Add(time.Hour)

	notYetValid := adminClaims(testDatabase)
	notYetValid.NotBefore = notYetValid.NotBefore.Add(time.Hour)

	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:supersecret"))

	tests := []struct {
		name   string
		header string
		status int
	}{
		{"Valid", "Bearer " + valid, http.StatusOK},
		{"ValidScheme", "bearer " + valid, http.StatusOK},
		{"NoHeader", "", http.StatusUnauthorized},
		{"BasicScheme", basic, http.StatusUnauthorized},
		{"EmptyToken", "Bearer ", http.StatusUnauthorized},
		{"Garbage", "Bearer not-a-token", http.StatusUnauthorized},
		{"Tampered", "Bearer " + tampered, http.StatusUnauthorized},
		{"UnknownKey", "Bearer " + unknownKey, http.StatusUnauthorized},
		{"UnknownUser", "Bearer " + signClaims(t, srv, unknownUser), http.StatusUnauthorized},
		{"Expired", "Bearer " + signClaims(t, srv, expired), http.StatusUnauthorized},
		{"NotYetValid", "Bearer " + signClaims(t, srv, notYetValid), http.StatusUnauthorized},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, clctPath, nil)
			r.Header.Set("Accept", mime.JSON.ContentType())
			if tc.header != "" {
				r.Header.Set("Authorization", tc.header)
			}
			srv.rootHandler().ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, "the request should be served or rejected as expected")

			if tc.status != http.StatusUnauthorized {
				return
			}

			require.Equal(t, bearerScheme, w.Header().Get("WWW-Authenticate"), "a rejected request should name the Bearer scheme")
			var reply api.Reply
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply), "the rejection should be a JSON reply")
			require.Equal(t, errors.ErrNotAuthenticated.Message, reply.Error, "every rejection should have the same message")
		})
	}
}

// Returns a different base64 character, so that the token no longer verifies.
func flip(c byte) string {
	if c == 'A' {
		return "B"
	}
	return "A"
}

// Routes that need no token are served without one, and the authenticate route answers
// with its own errors rather than the rejection of a token.
func TestPublicRoutes(t *testing.T) {
	srv, _ := newServer(t)
	srv.SetStatus(true, true)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	srv.rootHandler().ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, "the status should be served without a token")

	body := `{"username":"admin","password":"wrong"}`
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v1/authenticate", strings.NewReader(body))
	r.Header.Set("Content-Type", mime.JSON.ContentType())
	srv.rootHandler().ServeHTTP(w, r)
	require.Equal(t, http.StatusUnauthorized, w.Code, "a wrong password should be rejected by the authenticate route")
	require.Empty(t, w.Header().Get("WWW-Authenticate"), "the credentials should be rejected without the token challenge")

	var reply api.Reply
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply), "the rejection should be a JSON reply")
	require.Equal(t, errors.ErrInvalidCredentials.Message, reply.Error, "the authenticate route should report invalid credentials")

	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/v1/geese", nil)
	srv.rootHandler().ServeHTTP(w, r)
	require.Equal(t, http.StatusNotFound, w.Code, "a path that matches no route should be not found, not unauthorized")
}

// The access log of an authenticated request names the user of the token, and the access
// log of a rejected request names no user.
func TestAccessLogUser(t *testing.T) {
	srv, _ := newServer(t)
	srv.SetStatus(true, true)

	logs := captureLogs(t)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, clctPath, nil)
	authorize(t, srv, r)
	srv.rootHandler().ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, "the request with a valid token should be served")
	require.Equal(t, store.AdminUserID.String(), accessLogUser(t, logs.String()), "the access log should name the user of the token")

	logs.Reset()
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, clctPath, nil)
	srv.rootHandler().ServeHTTP(w, r)
	require.Equal(t, http.StatusUnauthorized, w.Code, "the request without a token should be rejected")
	require.Empty(t, accessLogUser(t, logs.String()), "the access log of a rejected request should name no user")
}

// Returns the user field of the access log line of the request, or an empty string if the
// line has none.
func accessLogUser(t *testing.T, logs string) string {
	t.Helper()
	for line := range strings.Lines(logs) {
		entry := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(line), &entry), "every log line should be JSON")
		if _, ok := entry[logger.HTTPRequestKey]; !ok {
			continue
		}
		user, _ := entry[logger.SubjectKey].(string)
		return user
	}
	require.Fail(t, "expected an access log line for the request")
	return ""
}

// Each path requires the audience that the Go client sends for it: the database named in
// the path for the resources of a database, and the management audience for everything
// else. The management audience is the replica's own system database.
func TestRequiredAudience(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"/v1/db", metadata.SystemDatabase},
		{"/v1/db/reef", metadata.SystemDatabase},
		{"/v1/db/reef/clct", "reef"},
		{"/v1/db/reef/clct/geese/obj/ducks", "reef"},
		{"/v1/db/Reef/clct", "reef"},
		{"/v1/db/honu/clct", metadata.SystemDatabase},
		{"/v1/status", metadata.SystemDatabase},
		{"/v1/backup", metadata.SystemDatabase},
		{"/v1/peers", metadata.SystemDatabase},
		{"/v1/peers/12", metadata.SystemDatabase},
	}

	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			require.Equal(t, tc.want, requiredAudience(tc.path), "expected the path to require the audience of its resource")
		})
	}
}

// A valid token is served only for the resource it was issued for: a management token
// cannot use the resources of a database, a database token cannot use the management
// routes or another database, and each refusal is a 403 that names no reason.
func TestAudienceRoutes(t *testing.T) {
	srv, _ := newServer(t)
	srv.SetStatus(true, true)

	tests := []struct {
		name     string
		method   string
		path     string
		audience string
		status   int
	}{
		{"ManagementOnManagement", http.MethodGet, "/v1/db", metadata.SystemDatabase, http.StatusOK},
		{"ManagementOnDatabaseRoute", http.MethodGet, clctPath, metadata.SystemDatabase, http.StatusForbidden},
		{"DatabaseOnSameDatabase", http.MethodGet, clctPath, testDatabase, http.StatusOK},
		{"DatabaseOnManagement", http.MethodGet, "/v1/db", testDatabase, http.StatusForbidden},
		{"DatabaseOnBackup", http.MethodGet, "/v1/backup", testDatabase, http.StatusForbidden},
		{"ManagementOnPeers", http.MethodGet, "/v1/peers", metadata.SystemDatabase, http.StatusOK},
		{"DatabaseOnPeers", http.MethodGet, "/v1/peers", testDatabase, http.StatusForbidden},
		{"DatabaseOnDeletePeer", http.MethodDelete, "/v1/peers/12", testDatabase, http.StatusForbidden},
		{"ManagementOnUsers", http.MethodGet, "/v1/users", metadata.SystemDatabase, http.StatusOK},
		{"DatabaseOnUsers", http.MethodGet, "/v1/users", testDatabase, http.StatusForbidden},
		{"DatabaseOnCreateUser", http.MethodPost, "/v1/users", testDatabase, http.StatusForbidden},
		{"DatabaseOnRetrieveUser", http.MethodGet, "/v1/users/admin", testDatabase, http.StatusForbidden},
		{"DatabaseOnDeleteUser", http.MethodDelete, "/v1/users/admin", testDatabase, http.StatusForbidden},
		{"DatabaseOnChangePassword", http.MethodPut, "/v1/users/admin/password", testDatabase, http.StatusForbidden},
		{"DatabaseOnOtherDatabase", http.MethodGet, clctPath, "other", http.StatusForbidden},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set("Accept", mime.JSON.ContentType())
			r.Header.Set("Authorization", "Bearer "+bearerToken(t, srv, tc.audience))
			srv.rootHandler().ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, "the token should be served or refused for the path")

			if tc.status != http.StatusForbidden {
				return
			}

			var reply api.Reply
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply), "the refusal should be a JSON reply")
			require.Equal(t, errors.ErrAccessDenied.Message, reply.Error, "every refusal should have the same message")
		})
	}
}
