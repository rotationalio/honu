package client

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"time"

	"go.rtnl.ai/honu/pkg/certs"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store/lamport"
)

// ClientOption allows us to configure the APIv1 client when it is created.
type ClientOption func(c *APIv1) error

// RequestOption configures a client request, such as RetrieveObject. An error means the
// option is invalid, and the request is not sent.
type RequestOption func(req *http.Request) error

//===========================================================================
// Client Options
//===========================================================================

// WithClient sets the http.Client that sends every request, such as a client with a
// custom transport. It cannot be combined with the transport options (WithTLSConfig,
// WithRootCAs, WithClientCertificate, WithCertificateChain, and WithHTTP1), with the
// certificate options of the DSN (see OptionTLSChain), or with a timeout (WithTimeout
// or the timeout option of the DSN), which configure the default client. The
// certificate environment variables do not apply to it.
func WithClient(client *http.Client) ClientOption {
	return func(c *APIv1) error {
		c.client = client
		return nil
	}
}

// WithFormat sets the format of request and reply bodies: mime.HONU (lani, the
// default), mime.MSGPACK, or mime.JSON. A value that cannot be encoded or decoded in the
// format, such as a collection in msgpack, is sent or received as JSON instead.
func WithFormat(format mime.MIME) ClientOption {
	return func(c *APIv1) error {
		switch format {
		case mime.HONU, mime.MSGPACK, mime.JSON:
			c.format = format
			return nil
		default:
			return ErrUnsupportedFormat
		}
	}
}

// WithTLSConfig sets the TLS configuration of connections with TLS. The configuration
// is cloned, and the options applied after it (such as WithRootCAs) modify the clone.
// The client requires TLS 1.3 or later whatever the configuration's MinVersion, and the
// tlsmode of the DSN decides whether the server is verified (see TLSMode).
func WithTLSConfig(cfg *tls.Config) ClientOption {
	return func(c *APIv1) error {
		c.transport.tls = cfg.Clone()
		return nil
	}
}

// WithRootCAs sets the certificate authorities that verify the certificate of the
// server in the verify and mutual TLS modes, instead of the system's.
func WithRootCAs(pool *x509.CertPool) ClientOption {
	return func(c *APIv1) error {
		c.transport.tlsConfig().RootCAs = pool
		return nil
	}
}

// WithClientCertificate sets the certificate that the client presents to a server that
// verifies its clients, which the mutual TLS mode requires.
func WithClientCertificate(cert tls.Certificate) ClientOption {
	return func(c *APIv1) error {
		c.transport.tlsConfig().Certificates = []tls.Certificate{cert}
		return nil
	}
}

// WithCertificateChain loads a certificate chain file in the format of a Honu replica
// (see pkg/certs) and connects with it as a replica does: the client presents the leaf
// certificate, and verifies the server with the certificate authorities of the chain
// (in the verify and mutual TLS modes).
func WithCertificateChain(path string) ClientOption {
	return func(c *APIv1) (err error) {
		var chain *certs.Chain
		if chain, err = certs.Load(path); err != nil {
			return fmt.Errorf("could not load certificate chain %s: %w", path, err)
		}

		cfg := c.transport.tlsConfig()
		cfg.Certificates = []tls.Certificate{chain.TLSCertificate()}
		cfg.RootCAs = chain.CAPool()
		return nil
	}
}

// WithTimeout limits the time of every request, including reading the reply, and
// takes precedence over the timeout option of the DSN; zero means no timeout. By
// default a request is limited only by its context, since a timeout also cuts off a
// stream that runs for longer than it. The timeout cannot be combined with WithClient,
// whose client has its own.
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *APIv1) error {
		if timeout < 0 {
			return ErrInvalidTimeout
		}
		c.timeout = &timeout
		return nil
	}
}

// WithHTTP1 uses HTTP/1.1 instead of HTTP/2, for example to connect through a proxy
// that does not support HTTP/2. Streams are supported over HTTP/1.1, but each one uses
// a connection of its own.
func WithHTTP1() ClientOption {
	return func(c *APIv1) error {
		c.transport.http1 = true
		return nil
	}
}

//===========================================================================
// Retrieve Options
//===========================================================================

const headerIfNoneMatch = "If-None-Match"

// IfNoneMatch makes a retrieve conditional on the entity tags. Each tag is a version,
// given as a lamport.Scalar or as a string in the form PID.VID (such as "8.12"), or the
// string "*", which matches any resource that exists. The client quotes the versions
// into strong entity tags, so the string must not be quoted already. If one of the tags
// matches the ETag of the resource, the server replies 304 Not Modified and the retrieve
// returns a nil value and ErrNotModified. A resource that does not exist is still an
// error, whatever the tags are. A string that is not one of these forms is rejected with
// ErrInvalidETag before the request is sent. Several IfNoneMatch options are combined.
func IfNoneMatch[T string | lamport.Scalar | *lamport.Scalar](tags ...T) RequestOption {
	return func(req *http.Request) (err error) {
		for _, tag := range tags {
			var etag string
			if etag, err = entityTag(tag); err != nil {
				return err
			}
			req.Header.Add(headerIfNoneMatch, etag)
		}
		return nil
	}
}

// Returns the entity tag for a version or the wildcard "*". A string must be a version
// in the form PID.VID, which lamport.Parse checks, so that the tag is quoted correctly.
func entityTag[T string | lamport.Scalar | *lamport.Scalar](tag T) (string, error) {
	switch v := any(tag).(type) {
	case string:
		if v == "*" {
			return v, nil
		}
		version, err := lamport.Parse(v)
		if err != nil {
			return "", fmt.Errorf("%w: %q", ErrInvalidETag, v)
		}
		return version.ETag(), nil
	case lamport.Scalar:
		return v.ETag(), nil
	case *lamport.Scalar:
		if v == nil {
			return "", fmt.Errorf("%w: nil version", ErrInvalidETag)
		}
		return v.ETag(), nil
	default:
		return "", ErrInvalidETag
	}
}
