// Package client implements the Go client for the HonuDB v1 REST API. The types that
// are sent over the wire are defined in pkg/api/v1, which the server also uses.
package client

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/tracing"
	"go.rtnl.ai/x/backoff"
)

const acceptLang = "en-US,en"

// The User-Agent of the client, with the version of the Honu module that it was built
// from, e.g. "HonuDB API Client/0.5.0-alpha.1".
var userAgent = "HonuDB API Client/" + pkg.Version(false)

// Client defines the service interface for interacting with the HonuDB service.
type Client interface {
	Status(context.Context) (*api.StatusReply, error)
	WaitForReady(context.Context) error
}

// New creates a new APIv1 client that implements the Client interface.
func New(endpoint string, opts ...ClientOption) (_ Client, err error) {
	c := &APIv1{format: mime.HONU}
	if c.endpoint, err = url.Parse(endpoint); err != nil {
		return nil, fmt.Errorf("could not parse endpoint: %s", err)
	}

	// Apply our options
	for _, opt := range opts {
		if err = opt(c); err != nil {
			return nil, err
		}
	}

	// If an http client isn't specified, create a default client.
	if c.client == nil {
		c.client = &http.Client{
			Transport:     nil,
			CheckRedirect: nil,
			Timeout:       30 * time.Second,
		}
	}

	return c, nil
}

// APIv1 implements the v1 Client interface for making requests to a honudb replica.
type APIv1 struct {
	endpoint *url.URL     // the base url for all requests
	client   *http.Client // used to make http requests to the server
	format   mime.MIME    // the format of request and reply bodies, see WithFormat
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
			return false, &api.StatusError{Code: rep.StatusCode, Reply: api.Reply{Success: false, Error: http.StatusText(rep.StatusCode)}}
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

func (s *APIv1) Retrieve(ctx context.Context, endpoint string, out any) (err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, endpoint, nil, nil); err != nil {
		return err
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
	// Resolve the URL reference from the path
	url := s.endpoint.ResolveReference(&url.URL{Path: path})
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
// the format of its Content-Type. If checkStatus is true, a reply whose status is not
// 2xx is returned as an *api.StatusError, decoded in whatever format the server used.
func (s *APIv1) Do(req *http.Request, data any, checkStatus bool) (rep *http.Response, err error) {
	req.Header.Set("Accept", s.decodeFormat(data).String())

	if rep, err = s.client.Do(req); err != nil {
		return rep, fmt.Errorf("could not execute request: %w", err)
	}
	defer rep.Body.Close()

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
