// Package client implements the Go client for the HonuDB v1 REST API. The types that
// are sent over the wire are defined in pkg/api/v1, which the server also uses.
package client

import (
	"context"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/tracing"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/backoff"
	"go.rtnl.ai/x/dsn"
)

const acceptLang = "en-US,en"

// The User-Agent of the client, with the version of the Honu module that it was built
// from, e.g. "HonuDB API Client/0.9.1-beta.1".
var userAgent = "HonuDB API Client/" + pkg.Version(false)

// Client defines the service interface for interacting with the HonuDB service.
type Client interface {
	Status(context.Context) (*api.StatusReply, error)
	WaitForReady(context.Context) error

	// Databases
	ListDatabases(context.Context) ([]*metadata.Database, error)
	CreateDatabase(context.Context, *metadata.Database) (*metadata.Database, error)
	RetrieveDatabase(ctx context.Context, name string, opts ...RequestOption) (*metadata.Database, error)
	DropDatabase(ctx context.Context, name string) error

	// Peers
	ListPeers(context.Context) ([]*metadata.Peer, error)
	CreatePeer(context.Context, *metadata.Peer) (*metadata.Peer, error)
	RetrievePeer(ctx context.Context, pid uint32, opts ...RequestOption) (*metadata.Peer, error)
	UpdatePeer(context.Context, *metadata.Peer) (*metadata.Peer, error)
	DeletePeer(ctx context.Context, pid uint32) error

	// Users
	ListUsers(context.Context) ([]*api.User, error)
	CreateUser(context.Context, *api.CreateUserRequest) (*api.User, error)
	RetrieveUser(ctx context.Context, user string, opts ...RequestOption) (*api.User, error)
	DeleteUser(ctx context.Context, user string) error
	ChangePassword(ctx context.Context, user, password string) (*api.User, error)

	// Backups
	Backup(ctx context.Context, w io.Writer, opts *BackupOptions) (int64, error)

	// Collections
	ListCollections(context.Context) ([]*metadata.Collection, error)
	CreateCollection(context.Context, *metadata.Collection) (*metadata.Collection, error)
	RetrieveCollection(ctx context.Context, collectionID string, opts ...RequestOption) (*metadata.Collection, error)
	UpdateCollection(context.Context, *metadata.Collection) (*metadata.Collection, error)
	DeleteCollection(ctx context.Context, collectionID string) error

	// Indexes
	ListIndexes(ctx context.Context, collectionID string) ([]*metadata.Index, error)
	CreateIndex(ctx context.Context, collectionID string, idx *metadata.Index) (*metadata.Index, error)
	RetrieveIndex(ctx context.Context, collectionID, indexID string) (*metadata.Index, error)
	UpdateIndex(ctx context.Context, collectionID string, idx *metadata.Index) (*metadata.Index, error)
	DeleteIndex(ctx context.Context, collectionID, indexID string) error
	Reindex(ctx context.Context, collectionID, indexID string) error
	QueryIndex(ctx context.Context, collectionID, indexID string, query *IndexQuery) iter.Seq2[*Object, error]
	LookupUnique(ctx context.Context, collectionID, indexID string, value any) (*Object, error)

	// Objects
	CreateObject(ctx context.Context, collectionID string, obj *Object) (*metadata.Metadata, error)
	ObjectExists(ctx context.Context, collectionID string, objectID ulid.ULID) (ObjectState, error)
	RetrieveObject(ctx context.Context, collectionID string, objectID ulid.ULID, opts ...RequestOption) (*Object, error)
	RetrieveMetadata(ctx context.Context, collectionID string, objectID ulid.ULID, opts ...RequestOption) (*metadata.Metadata, error)
	UpdateObject(ctx context.Context, collectionID string, obj *Object, expected *lamport.Scalar) (*metadata.Metadata, error)
	DeleteObject(ctx context.Context, collectionID string, objectID ulid.ULID) error
	DestroyObject(ctx context.Context, collectionID string, objectID ulid.ULID) error
	CountObjects(ctx context.Context, collectionID string) (uint64, error)
	ListObjects(ctx context.Context, collectionID string, opts *ListOptions) iter.Seq2[*Object, error]

	// Versions of an object
	ListVersions(ctx context.Context, collectionID string, objectID ulid.ULID) iter.Seq2[*Object, error]
	RetrieveVersion(ctx context.Context, collectionID string, objectID ulid.ULID, version lamport.Scalar, opts ...RequestOption) (*Object, error)
	RestoreVersion(ctx context.Context, collectionID string, objectID ulid.ULID, version lamport.Scalar) (*metadata.Metadata, error)
}

// New creates a client of the Honu replica described by the DSN, such as
// honu://localhost:3264/reef?tlsmode=verify (see TLSMode). The path of the DSN names
// the database whose collections, objects, and indexes the client accesses; a client
// whose DSN has no database returns ErrNoDatabase from those methods. A DSN that cannot
// be parsed, or whose path is not a valid database name, returns ErrInvalidDSN.
func New(uri string, opts ...ClientOption) (_ Client, err error) {
	var d *dsn.DSN
	if d, err = dsn.Parse(uri); err != nil {
		return nil, errors.Join(ErrInvalidDSN, err)
	}
	return NewDSN(d, opts...)
}

// NewDSN creates a client of the Honu replica described by a parsed DSN (see New).
func NewDSN(d *dsn.DSN, opts ...ClientOption) (_ Client, err error) {
	if err = checkDSN(d); err != nil {
		return nil, err
	}

	c := &APIv1{dsn: d.Clone(), database: metadata.CanonicalName(d.Path), format: mime.HONU}
	if c.tlsMode, err = tlsMode(d); err != nil {
		return nil, err
	}

	var dsnTimeout time.Duration
	if dsnTimeout, err = timeout(d); err != nil {
		return nil, err
	}

	addr := net.JoinHostPort(d.Host, strconv.Itoa(int(port(d))))
	c.endpoint = &url.URL{Scheme: scheme(c.tlsMode), Host: addr}

	// Apply our options
	for _, opt := range opts {
		if err = opt(c); err != nil {
			return nil, err
		}
	}

	// WithTimeout takes precedence over the timeout option of the DSN.
	if c.timeout == nil && dsnTimeout > 0 {
		c.timeout = &dsnTimeout
	}

	// A client supplied with WithClient already has its transport and timeout, and its
	// transport must support the scheme of the TLS mode (https unless TLS is disabled).
	// The certificate environment variables do not apply to it.
	if c.client != nil {
		if c.transport.set() || c.timeout != nil || !dsnCertFiles(d).empty() {
			return nil, ErrClientTransport
		}
		c.attachCredentials(d)
		return c, nil
	}

	// Certificates located by the DSN or the environment fill in what the options did
	// not set (see OptionTLSChain). Without TLS, the environment is ignored.
	if c.tlsMode != TLSDisable {
		if err = c.transport.applyCertFiles(dsnCertFiles(d), envCertFiles()); err != nil {
			return nil, err
		}
	}

	// Otherwise create a client with a transport for the TLS mode (see transport).
	var transport http.RoundTripper
	if transport, err = c.transport.transport(c.tlsMode, addr); err != nil {
		return nil, err
	}

	// The client has no timeout unless one is set, since a timeout limits the whole
	// request, including reading the reply, and would cut off a long stream. Requests
	// are limited by their context instead.
	c.client = &http.Client{Transport: transport}
	if c.timeout != nil {
		c.client.Timeout = *c.timeout
	}
	c.attachCredentials(d)
	return c, nil
}

// APIv1 implements the v1 Client interface for making requests to a honudb replica.
type APIv1 struct {
	dsn       *dsn.DSN        // the dsn that the client was created with
	database  string          // the canonical name of the database in the dsn, if any
	tlsMode   TLSMode         // the tls mode of the dsn
	endpoint  *url.URL        // the base url for all requests
	client    *http.Client    // used to make http requests to the server
	format    mime.MIME       // the format of request and reply bodies, see WithFormat
	transport transportConfig // the transport options of the default client
	timeout   *time.Duration  // the timeout of every request, nil for no timeout
	session   *session        // the credentials and tokens, nil if the DSN has no username
	plain     *http.Client    // sends the authenticate requests, set with session
}

// Ensure the APIv1 implements the Client interface
var _ Client = &APIv1{}

//===========================================================================
// Client Methods
//===========================================================================

const statusEP = "/v1/status"

func (s *APIv1) Status(ctx context.Context) (out *api.StatusReply, err error) {
	// Make the HTTP request
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, statusEP, nil, nil); err != nil {
		return nil, err
	}

	// NOTE: we cannot use s.Do because a server in maintenance mode replies with its
	// status and 503 Service Unavailable.
	out = &api.StatusReply{}
	req.Header.Set("Accept", s.decodeFormat(out).String())

	var rep *http.Response
	if rep, err = s.client.Do(req); err != nil {
		return nil, err
	}
	defer rep.Body.Close()

	if rep.StatusCode != http.StatusOK && rep.StatusCode != http.StatusServiceUnavailable {
		return nil, decodeError(rep)
	}

	if err = decode(rep, out); err != nil {
		return nil, fmt.Errorf("could not deserialize status reply: %w", err)
	}
	return out, nil
}

//===========================================================================
// Client Utility Methods
//===========================================================================

// Wait for ready polls the node's status endpoint until it responds with an 200
// response, retrying with exponential backoff or until the context deadline is expired.
// If the user does not supply a context with a deadline, then a default deadline of
// 5 minutes is used so that this method does not block indefinitely. If the node API
// service is ready (e.g. responds to a status request) then no error is returned,
// otherwise an error is returned if the node never responds.
//
// NOTE: if the node returns a 503 Service Unavailable because it is in maintenance
// mode, this method will continue to wait until the deadline for the node to exit
// from maintenance mode and be ready again.
func (s *APIv1) WaitForReady(ctx context.Context) (err error) {
	// If context does not have a deadline, create a context with a default deadline.
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}

	// Create the status request to send until ready
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, "/v1/status", nil, nil); err != nil {
		return err
	}

	// Create a closure to repeatedly call the status endpoint
	checkReady := func() (_ bool, err error) {
		var rep *http.Response
		if rep, err = s.client.Do(req); err != nil {
			return false, err
		}
		defer rep.Body.Close()

		if rep.StatusCode < 200 || rep.StatusCode >= 300 {
			return false, &errors.StatusError{Code: rep.StatusCode, Message: http.StatusText(rep.StatusCode)}
		}
		return true, nil
	}

	// Create notification handler for backoff
	notify := func(err error, delay time.Duration) {
		// Use the slog default logger rather than the honu logger package so that
		// importing the client does not reconfigure the caller's logging.
		slog.Default().LogAttrs(ctx, slog.LevelWarn, "waiting to connect to HonuDB node",
			slog.Any("error", err),
			slog.String("endpoint", s.endpoint.String()),
			slog.Duration("delay", delay),
		)
	}

	if _, err = backoff.Retry(ctx, checkReady, backoff.WithNotify(notify)); err != nil {
		return err
	}
	return nil
}

//===========================================================================
// REST Resource Methods
//===========================================================================

func (s *APIv1) Create(ctx context.Context, endpoint string, in, out any) (err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodPost, endpoint, in, nil); err != nil {
		return err
	}

	if _, err = s.Do(req, out, true); err != nil {
		return err
	}
	return nil
}

func (s *APIv1) Retrieve(ctx context.Context, endpoint string, out any, opts ...RequestOption) (err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, endpoint, nil, nil); err != nil {
		return err
	}

	for _, opt := range opts {
		if err = opt(req); err != nil {
			return err
		}
	}

	if _, err = s.Do(req, out, true); err != nil {
		return err
	}
	return nil
}

func (s *APIv1) Update(ctx context.Context, endpoint string, in, out any) (err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodPut, endpoint, in, nil); err != nil {
		return err
	}

	if _, err = s.Do(req, out, true); err != nil {
		return err
	}
	return nil
}

func (s *APIv1) Delete(ctx context.Context, endpoint string) (err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodDelete, endpoint, nil, nil); err != nil {
		return err
	}

	if _, err = s.Do(req, nil, true); err != nil {
		return err
	}
	return nil
}

//===========================================================================
// Helper Methods
//===========================================================================

func (s *APIv1) NewRequest(ctx context.Context, method, path string, data any, params *url.Values) (req *http.Request, err error) {
	// Resolve the URL reference from the path, which is escaped: values in the path,
	// such as a collection name, are escaped with url.PathEscape.
	var ref *url.URL
	if ref, err = url.Parse(path); err != nil {
		return nil, fmt.Errorf("could not parse request path: %w", err)
	}

	url := s.endpoint.ResolveReference(ref)
	if params != nil && len(*params) > 0 {
		url.RawQuery = params.Encode()
	}

	// The body is sent in the client's format if the data can be encoded in it.
	var (
		body   io.Reader
		format mime.MIME
	)

	if data != nil {
		format = s.encodeFormat(data)
		if body, err = encode(format, data); err != nil {
			return nil, err
		}
	}

	// Create the http request
	if req, err = http.NewRequestWithContext(ctx, method, url.String(), body); err != nil {
		return nil, fmt.Errorf("could not create request: %s", err)
	}

	// Set the headers on the request
	// Accept is set again by Do, which knows the type of the reply; it defaults to the
	// client's format.
	req.Header.Add("User-Agent", userAgent)
	req.Header.Add("Accept", s.format.String())
	req.Header.Add("Accept-Language", acceptLang)
	if data != nil {
		req.Header.Add("Content-Type", format.ContentType())
	}

	// If there is a request ID on the context, set it on the request, otherwise generate one
	requestID, ok := tracing.RequestID(ctx)
	if !ok {
		requestID = tracing.NewRequestID()
	}
	req.Header.Add(tracing.RequestIDHeader, requestID)

	return req, nil
}

// Do executes an http request against the server, performs error checking, and
// decodes the reply into data. The request accepts the client's format if data can be
// decoded from it, and JSON otherwise (see decodeFormat), and the reply is decoded in
// the format of its Content-Type. A 304 Not Modified reply, which a conditional request
// receives when its entity tags match, is returned as ErrNotModified without decoding.
// If checkStatus is true, any other reply whose status is not 2xx is returned as an
// *errors.StatusError, decoded in whatever format the server used.
func (s *APIv1) Do(req *http.Request, data any, checkStatus bool) (rep *http.Response, err error) {
	req.Header.Set("Accept", s.decodeFormat(data).String())

	if rep, err = s.client.Do(req); err != nil {
		return rep, fmt.Errorf("could not execute request: %w", err)
	}
	defer rep.Body.Close()

	if rep.StatusCode == http.StatusNotModified {
		return rep, ErrNotModified
	}

	if checkStatus && (rep.StatusCode < 200 || rep.StatusCode >= 300) {
		return rep, decodeError(rep)
	}

	if data != nil && rep.StatusCode >= 200 && rep.StatusCode < 300 && rep.StatusCode != http.StatusNoContent {
		if err = decode(rep, data); err != nil {
			return rep, err
		}
	}
	return rep, nil
}
