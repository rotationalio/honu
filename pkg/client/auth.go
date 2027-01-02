package client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/x/dsn"
)

// A token that expires within this window is replaced before a request sends it, so
// that a request does not fail because its token expired while it was being sent.
const refreshWindow = time.Minute

// session holds the credentials of a client, which come from the username and password
// of its DSN, and the token of each audience. The audience of a token is the replica,
// named by metadata.SystemDatabase, or one database, named by its canonical name.
type session struct {
	username string
	password string

	mu     sync.Mutex // guards password and tokens, which holds a token for each audience
	tokens map[string]*token
}

// token is the bearer token of one audience. The value and expiry are only read or
// written while holding the semaphore, so that concurrent requests do not authenticate
// more than once: the holder refreshes the token, and the others wait for it.
type token struct {
	sem     chan struct{} // holds one value while a goroutine uses or refreshes the token
	value   string
	expires time.Time
}

func newSession(username, password string) *session {
	return &session{
		username: username,
		password: password,
		tokens:   make(map[string]*token),
	}
}

// Returns the username and password that the client authenticates with.
func (s *session) credentials() *api.AuthenticateRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &api.AuthenticateRequest{Username: s.username, Password: s.password}
}

// Records the new password of the user, if it is the user of the session. Tokens that
// the session holds stay valid, and the password is used to replace them.
func (s *session) changePassword(username, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if username == s.username {
		s.password = password
	}
}

// Returns the token of the audience, creating it if it does not exist yet.
func (s *session) token(audience string) *token {
	s.mu.Lock()
	defer s.mu.Unlock()

	tok, ok := s.tokens[audience]
	if !ok {
		tok = &token{sem: make(chan struct{}, 1)}
		s.tokens[audience] = tok
	}
	return tok
}

// Returns true if the token is held and expires after the refresh window.
func (t *token) fresh(now time.Time) bool {
	return t.value != "" && now.Add(refreshWindow).Before(t.expires)
}

// Takes the semaphore of the token, or returns the error of the context if it is done
// before the token is free.
func (t *token) acquire(ctx context.Context) error {
	select {
	case t.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("could not wait for the token of the client: %w", ctx.Err())
	}
}

func (t *token) release() {
	<-t.sem
}

// Returns the audience that a request path needs a token for, or false if it needs none.
//
// The replica's own resources, such as the database catalog at /v1/db and the status at
// /v1/status, use the replica's audience. The resources of a database, such as its
// collections at /v1/db/{db}/clct, use the audience of that database. The authenticate
// routes and the paths outside of /v1, such as the health probes, need no token.
func audience(path string) (string, bool) {
	if !strings.HasPrefix(path, "/v1/") || path == statusEP {
		return "", false
	}

	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	switch {
	case len(parts) == 2 && parts[1] == "authenticate":
		return "", false
	case len(parts) == 4 && parts[1] == "db" && parts[3] == "authenticate":
		return "", false
	case len(parts) > 3 && parts[1] == "db" && metadata.CanonicalName(parts[2]) != metadata.SystemDatabase:
		return metadata.CanonicalName(parts[2]), true
	default:
		return metadata.SystemDatabase, true
	}
}

// authTransport sends each request with the token of its audience. Before a request is
// sent, the token is replaced if it expires within the refresh window. If the server
// replies 401, the token is refreshed once and the request is sent again; if that does
// not succeed, the 401 reply is returned to the caller.
type authTransport struct {
	api  *APIv1
	base http.RoundTripper
}

// RoundTrip implements http.RoundTripper. The request is not modified: a copy with the
// token is sent.
func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	aud, ok := audience(req.URL.Path)
	if !ok {
		return t.base.RoundTrip(req)
	}

	tok := t.api.session.token(aud)
	value, err := t.api.currentToken(req.Context(), tok, aud)
	if err != nil {
		closeBody(req)
		return nil, err
	}

	rep, err := t.base.RoundTrip(withToken(req, value))
	if err != nil || rep.StatusCode != http.StatusUnauthorized {
		return rep, err
	}

	// A request whose body cannot be sent again cannot be retried.
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		return rep, nil
	}

	// The 401 reply is kept in memory so that it can be returned if the retry does not
	// go ahead, since the caller reads the body of the reply to report the error.
	if rep, err = bufferBody(rep); err != nil {
		return nil, err
	}

	fresh, err := t.api.refreshToken(req.Context(), tok, aud, value)
	if err != nil {
		// The 401 is returned to the caller, so the reason is logged here at the debug
		// level. Neither the password nor a token is logged.
		slog.Default().LogAttrs(req.Context(), slog.LevelDebug, "could not refresh the token after a 401; returning the 401 reply",
			slog.String("audience", aud),
			slog.String("endpoint", t.api.endpoint.String()),
			slog.Any("error", err),
		)
		return rep, nil
	}

	retry := withToken(req, fresh)
	if req.Body != nil && req.Body != http.NoBody {
		if retry.Body, err = req.GetBody(); err != nil {
			return rep, nil
		}
	}
	return t.base.RoundTrip(retry)
}

// Returns a copy of the request that sends the token as its bearer credential.
func withToken(req *http.Request, value string) *http.Request {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+value)
	return r
}

// Closes the body of a request that is not sent, as a RoundTripper must.
func closeBody(req *http.Request) {
	if req.Body != nil {
		req.Body.Close()
	}
}

// Reads the body of the reply into memory and replaces it with a reader of the same
// bytes, so that the reply can be read again.
func bufferBody(rep *http.Response) (*http.Response, error) {
	data, err := io.ReadAll(rep.Body)
	rep.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("could not read the reply: %w", err)
	}
	rep.Body = io.NopCloser(bytes.NewReader(data))
	return rep, nil
}

// Returns the token value that a request should send for the audience: the current
// token if it is fresh, otherwise a new token from the server. The semaphore of the
// token is held while it is refreshed, so that concurrent requests wait for one refresh.
func (s *APIv1) currentToken(ctx context.Context, tok *token, aud string) (string, error) {
	if err := tok.acquire(ctx); err != nil {
		return "", err
	}
	defer tok.release()

	if tok.fresh(time.Now()) {
		return tok.value, nil
	}
	return s.authenticate(ctx, tok, aud)
}

// Replaces a token that the server rejected with 401. The token is refreshed only if it
// is still the token that was sent. If another request refreshed it in the meantime, the
// new token is returned, so that concurrent 401s cause a single authenticate request.
func (s *APIv1) refreshToken(ctx context.Context, tok *token, aud, used string) (string, error) {
	if err := tok.acquire(ctx); err != nil {
		return "", err
	}
	defer tok.release()

	if tok.value != used {
		return tok.value, nil
	}
	return s.authenticate(ctx, tok, aud)
}

// Requests a token for the audience with the credentials of the client, and stores it
// in the token. The caller holds the semaphore of the token. The request is sent with
// the plain client, which does not add tokens, so that it does not refresh itself.
func (s *APIv1) authenticate(ctx context.Context, tok *token, aud string) (string, error) {
	path := "/v1/authenticate"
	if aud != metadata.SystemDatabase {
		path = "/v1/db/" + url.PathEscape(aud) + "/authenticate"
	}

	in := s.session.credentials()
	req, err := s.NewRequest(ctx, http.MethodPost, path, in, nil)
	if err != nil {
		return "", err
	}

	out := &api.AuthenticateReply{}
	req.Header.Set("Accept", s.decodeFormat(out).String())

	var rep *http.Response
	if rep, err = s.plain.Do(req); err != nil {
		return "", fmt.Errorf("could not authenticate: %w", err)
	}
	defer rep.Body.Close()

	if rep.StatusCode != http.StatusOK {
		return "", decodeError(rep)
	}

	if err = decode(rep, out); err != nil {
		return "", fmt.Errorf("could not decode the authentication reply: %w", err)
	}

	tok.value = out.Token
	tok.expires = out.Expires
	return tok.value, nil
}

// Adds the credentials of the DSN to the client, if it has a username. The transport of
// the client is wrapped, so that every request is sent with a token; the plain client
// keeps the transport that the client had, and sends the authenticate requests.
func (s *APIv1) attachCredentials(d *dsn.DSN) {
	if d.User == nil || d.User.Username == "" {
		return
	}

	s.session = newSession(d.User.Username, d.User.Password)
	s.plain = s.client

	base := s.client.Transport
	if base == nil {
		base = http.DefaultTransport
	}

	wrapped := *s.client
	wrapped.Transport = &authTransport{api: s, base: base}
	s.client = &wrapped
}
