package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/mime"
)

// The audience of each request path, and whether the path needs a token at all.
func TestAudience(t *testing.T) {
	tests := []struct {
		path     string
		audience string
		token    bool
	}{
		{"/v1/status", "", false},
		{"/v1/authenticate", "", false},
		{"/v1/db/reef/authenticate", "", false},
		{"/healthz", "", false},
		{"/readyz", "", false},
		{"/v1/db", "honu", true},
		{"/v1/db/reef", "honu", true},
		{"/v1/db/honu/clct", "honu", true},
		{"/v1/db/reef/clct", "reef", true},
		{"/v1/db/reef/clct/ducks/obj/01JZ8V4X3B5N8R9T2K7M6P4Q1S", "reef", true},
		{"/v1/db/Reef/clct", "reef", true},
		{"/v1/geese", "honu", true},
	}

	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			audience, ok := audience(tc.path)
			require.Equal(t, tc.token, ok, "expected the path to need a token only if it is an API resource")
			require.Equal(t, tc.audience, audience, "expected the path to use the audience of its resource")
		})
	}
}

// The fake replica authenticates the credentials of the client, issues tokens for an
// audience, and checks the bearer token of each API request, without the rest of the
// server. It counts the authenticate requests, so that a test can check how many were
// made.
type fakeReplica struct {
	sync.Mutex
	username  string
	password  string
	lifetime  time.Duration
	reject    bool              // reject every API request with 401, whatever its token
	tokens    map[string]string // the audience of each token that was issued
	revoked   map[string]bool   // tokens that the server no longer accepts
	issued    int
	authCalls int
	audiences []string // the audience of each authenticate request
}

func newFakeReplica(lifetime time.Duration) *fakeReplica {
	return &fakeReplica{
		username: "ada",
		password: "lovelace analytical engine",
		lifetime: lifetime,
		tokens:   make(map[string]string),
		revoked:  make(map[string]bool),
	}
}

// Revokes every token that has been issued, so that the next request is rejected.
func (f *fakeReplica) revokeAll() {
	f.Lock()
	defer f.Unlock()
	for token := range f.tokens {
		f.revoked[token] = true
	}
}

func (f *fakeReplica) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/status":
		writeJSON(w, http.StatusOK, &api.StatusReply{Status: "ok"})
	case strings.HasSuffix(r.URL.Path, "/authenticate"):
		f.authenticate(w, r)
	default:
		f.api(w, r)
	}
}

func (f *fakeReplica) authenticate(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	f.authCalls++

	audience := "honu"
	if parts := strings.Split(r.URL.Path, "/"); len(parts) == 5 {
		audience = parts[3]
	}
	f.audiences = append(f.audiences, audience)

	req := &api.AuthenticateRequest{}
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		writeJSON(w, http.StatusBadRequest, &api.Reply{Error: "could not decode the request"})
		return
	}

	if req.Username != f.username || req.Password != f.password {
		writeJSON(w, http.StatusUnauthorized, &api.Reply{Error: "invalid username or password"})
		return
	}

	f.issued++
	token := fmt.Sprintf("token-%d", f.issued)
	f.tokens[token] = audience
	writeJSON(w, http.StatusOK, &api.AuthenticateReply{Token: token, Expires: time.Now().Add(f.lifetime).UTC().Truncate(time.Second)})
}

func (f *fakeReplica) api(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()

	if f.reject {
		writeJSON(w, http.StatusUnauthorized, &api.Reply{Error: "token rejected"})
		return
	}

	audience := "honu"
	if parts := strings.Split(r.URL.Path, "/"); len(parts) > 3 && parts[2] == "db" {
		audience = parts[3]
	}

	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if got, ok := f.tokens[token]; !ok || f.revoked[token] || got != audience {
		writeJSON(w, http.StatusUnauthorized, &api.Reply{Error: "token rejected"})
		return
	}
	writeJSON(w, http.StatusOK, []string{})
}

// Changes the password that the replica accepts, so that a refresh is rejected.
func (f *fakeReplica) changePassword(password string) {
	f.Lock()
	defer f.Unlock()
	f.password = password
}

func (f *fakeReplica) calls() int {
	f.Lock()
	defer f.Unlock()
	return f.authCalls
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", mime.JSON.ContentType())
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// Starts the fake replica and returns a client whose DSN has the username and password,
// and the database reef.
func newFakeClient(t *testing.T, fake *fakeReplica, user, password string) Client {
	t.Helper()
	// The client speaks HTTP/2 without TLS, as the replica does, so the fake does too.
	srv := httptest.NewUnstartedServer(fake)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err, "could not parse the url of the fake replica")

	dsn := &url.URL{Scheme: "honu", Host: u.Host, Path: "/reef", RawQuery: "tlsmode=disable"}
	if user != "" {
		dsn.User = url.UserPassword(user, password)
	}

	c, err := New(dsn.String(), WithFormat(mime.JSON))
	require.NoError(t, err, "expected the client to be created")
	return c
}

func TestCredentials(t *testing.T) {
	t.Run("AuthenticatesOncePerAudience", func(t *testing.T) {
		fake := newFakeReplica(time.Hour)
		c := newFakeClient(t, fake, fake.username, fake.password)

		for range 3 {
			_, err := c.ListCollections(context.Background())
			require.NoError(t, err, "expected the collections to be listed with a token")
		}
		require.Equal(t, 1, fake.calls(), "expected a fresh token to be reused for the database")

		_, err := c.ListDatabases(context.Background())
		require.NoError(t, err, "expected the databases to be listed with a management token")
		require.Equal(t, []string{"reef", "honu"}, fake.audiences, "expected a token for the database and one for the replica")
	})

	t.Run("RefreshesTokenInsideWindow", func(t *testing.T) {
		// A token that lasts less than the refresh window is replaced before each request.
		fake := newFakeReplica(30 * time.Second)
		c := newFakeClient(t, fake, fake.username, fake.password)

		for range 3 {
			_, err := c.ListCollections(context.Background())
			require.NoError(t, err, "expected the collections to be listed with a fresh token")
		}
		require.Equal(t, 3, fake.calls(), "expected each request to authenticate because its token expires within the refresh window")
	})

	t.Run("RetriesOnceAfterUnauthorized", func(t *testing.T) {
		fake := newFakeReplica(time.Hour)
		c := newFakeClient(t, fake, fake.username, fake.password)

		_, err := c.ListCollections(context.Background())
		require.NoError(t, err, "expected the first request to succeed")

		fake.revokeAll()
		_, err = c.ListCollections(context.Background())
		require.NoError(t, err, "expected the request to be retried with a new token after the server rejected the token")
		require.Equal(t, 2, fake.calls(), "expected one refresh after the rejected token")
	})

	t.Run("ReturnsUnauthorizedAfterRetry", func(t *testing.T) {
		fake := newFakeReplica(time.Hour)
		fake.reject = true
		c := newFakeClient(t, fake, fake.username, fake.password)

		_, err := c.ListCollections(context.Background())
		var serr *errors.StatusError
		require.ErrorAs(t, err, &serr, "expected the error to be a status error")
		require.Equal(t, http.StatusUnauthorized, serr.Code, "expected the 401 to be returned once the retry was rejected")
		require.Equal(t, 2, fake.calls(), "expected one authenticate for the first request and one refresh, with no further retries")
	})

	t.Run("WrongPassword", func(t *testing.T) {
		fake := newFakeReplica(time.Hour)
		c := newFakeClient(t, fake, fake.username, "wrong")

		_, err := c.ListCollections(context.Background())
		var serr *errors.StatusError
		require.ErrorAs(t, err, &serr, "expected the failed authentication to be a status error")
		require.Equal(t, http.StatusUnauthorized, serr.Code, "expected the replica's 401 for the credentials to be returned")
		require.Equal(t, 1, fake.calls(), "expected no retry when the credentials are rejected")
	})

	t.Run("NoCredentials", func(t *testing.T) {
		fake := newFakeReplica(time.Hour)
		c := newFakeClient(t, fake, "", "")

		_, err := c.ListCollections(context.Background())
		require.Error(t, err, "expected the fake replica to reject a request without a token")
		require.Equal(t, 0, fake.calls(), "expected a DSN without a username to send no authenticate requests")
	})

	t.Run("StatusNeedsNoToken", func(t *testing.T) {
		fake := newFakeReplica(time.Hour)
		c := newFakeClient(t, fake, fake.username, fake.password)

		_, err := c.Status(context.Background())
		require.NoError(t, err, "expected the status to be read without a token")
		require.Equal(t, 0, fake.calls(), "expected the status to need no authenticate request")
	})

	t.Run("ConcurrentRefreshAuthenticatesOnce", func(t *testing.T) {
		// Every request sends the token that the server has revoked, so all of them are
		// rejected and need a new token. Only one of them may authenticate.
		fake := newFakeReplica(time.Hour)
		c := newFakeClient(t, fake, fake.username, fake.password)

		_, err := c.ListCollections(context.Background())
		require.NoError(t, err, "expected the first request to succeed")
		fake.revokeAll()

		var wg sync.WaitGroup
		errs := make(chan error, 50)
		for range 50 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := c.ListCollections(context.Background())
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			require.NoError(t, err, "expected every concurrent request to succeed with the refreshed token")
		}
		require.Equal(t, 2, fake.calls(), "expected concurrent requests that were rejected to share one refresh")
	})

	t.Run("CancelledWhileWaitingForToken", func(t *testing.T) {
		fake := newFakeReplica(time.Hour)
		c := newFakeClient(t, fake, fake.username, fake.password).(*APIv1)

		// Another request holds the token, so this one waits until its context is done.
		tok := c.session.token("reef")
		tok.sem <- struct{}{}
		defer tok.release()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		_, err := c.ListCollections(ctx)
		require.ErrorIs(t, err, context.DeadlineExceeded, "expected a request waiting for a token to give up when its context is done")
		require.Equal(t, 0, fake.calls(), "expected no authenticate request while the token is held by another request")
	})
}

// A request whose body cannot be sent again is not retried after a 401, since the retry
// would send an empty body. The 401 is returned, and the token is not refreshed.
func TestNoRetryWithoutGetBody(t *testing.T) {
	fake := newFakeReplica(time.Hour)
	c := newFakeClient(t, fake, fake.username, fake.password).(*APIv1)
	_, err := c.ListCollections(context.Background())
	require.NoError(t, err, "expected the first request to succeed")

	fake.revokeAll()
	req, err := http.NewRequest(http.MethodPost, c.endpoint.String()+"/v1/db/reef/clct", io.NopCloser(strings.NewReader("{}")))
	require.NoError(t, err, "could not create the request")
	require.Nil(t, req.GetBody, "expected the body to have no GetBody, so that it cannot be sent again")

	rep, err := c.client.Do(req)
	require.NoError(t, err, "expected the request to be sent")
	defer rep.Body.Close()
	require.Equal(t, http.StatusUnauthorized, rep.StatusCode, "expected the 401 to be returned for a body that cannot be retried")
	require.Equal(t, 1, fake.calls(), "expected no refresh after the 401 for a body that cannot be retried")
}

// A refresh that the replica rejects is logged at the debug level, with the audience and
// the error, and the 401 is returned to the caller. The log never has the password or a
// token.
func TestRefreshFailureLogged(t *testing.T) {
	fake := newFakeReplica(time.Hour)
	c := newFakeClient(t, fake, fake.username, fake.password)

	_, err := c.ListCollections(context.Background())
	require.NoError(t, err, "expected the first request to succeed")

	// The replica now rejects the password, and the token is revoked, so the refresh fails.
	fake.changePassword("changed")
	fake.revokeAll()

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	_, err = c.ListCollections(context.Background())
	var serr *errors.StatusError
	require.ErrorAs(t, err, &serr, "expected the 401 to be returned when the refresh fails")
	require.Equal(t, http.StatusUnauthorized, serr.Code, "expected the 401 of the request to be returned")

	require.Contains(t, logs.String(), "could not refresh the token after a 401", "expected the refresh failure to be logged")
	require.Contains(t, logs.String(), "audience=reef", "expected the log to name the audience of the token")
	require.NotContains(t, logs.String(), "lovelace", "expected the log not to contain the password")
	require.NotContains(t, logs.String(), "token-", "expected the log not to contain a token")
}
