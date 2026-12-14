package client

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"time"

	"go.rtnl.ai/honu/pkg/certs"
	"go.rtnl.ai/honu/pkg/mime"
)

// ClientOption allows us to configure the APIv1 client when it is created.
type ClientOption func(c *APIv1) error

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
