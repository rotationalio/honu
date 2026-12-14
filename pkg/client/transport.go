package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"sync"

	"go.rtnl.ai/honu/pkg/errors"
)

// The transport options of a client that does not supply its own http.Client (see
// WithClient), collected by the options and used by New to create the transport.
type transportConfig struct {
	tls   *tls.Config // the TLS configuration, nil until a TLS option is applied
	http1 bool        // use HTTP/1.1 instead of HTTP/2
}

// Returns the TLS configuration of the transport, creating it the first time a TLS
// option is applied.
func (t *transportConfig) tlsConfig() *tls.Config {
	if t.tls == nil {
		t.tls = &tls.Config{}
	}
	return t.tls
}

// Returns true if any transport option was applied.
func (t *transportConfig) set() bool {
	return t.tls != nil || t.http1
}

// Sets the certificate authorities and the client certificate that the ClientOptions
// did not set, from the DSN and then from the environment.
func (t *transportConfig) applyCertFiles(sources ...certFiles) (err error) {
	for _, files := range sources {
		if files.empty() {
			continue
		}

		// Only the settings that no option or earlier source has set are loaded.
		roots := t.tls == nil || t.tls.RootCAs == nil
		cert := t.tls == nil || (len(t.tls.Certificates) == 0 && t.tls.GetClientCertificate == nil)
		if !roots && !cert {
			return nil
		}

		var (
			pool        *x509.CertPool
			certificate *tls.Certificate
		)

		if pool, certificate, err = files.load(roots, cert); err != nil {
			return err
		}

		if pool != nil {
			t.tlsConfig().RootCAs = pool
		}

		if certificate != nil {
			t.tlsConfig().Certificates = []tls.Certificate{*certificate}
		}
	}
	return nil
}

// Returns the scheme of the requests that the client sends in the TLS mode. Requests
// in the prefer mode are sent as https and the transport changes them to http if the
// server does not support TLS (see preferTransport).
func scheme(mode TLSMode) string {
	if mode == TLSDisable {
		return "http"
	}
	return "https"
}

// Creates the transport of the client for the TLS mode and the address of the server.
//
// The client speaks HTTP/2 by default: over TLS it is negotiated with ALPN (with
// HTTP/1.1 as a fallback for a server that does not offer it), and in cleartext it is
// spoken with prior knowledge, since the Honu server does not support the HTTP/1.1
// Upgrade header. WithHTTP1 uses HTTP/1.1 for both.
//
// Every connection over TLS uses TLS 1.3 or later, as the Honu server requires.
func (t *transportConfig) transport(mode TLSMode, addr string) (_ http.RoundTripper, err error) {
	switch mode {
	case TLSDisable:
		if t.tls != nil {
			return nil, ErrTLSDisabled
		}
		return t.cleartext(), nil

	case TLSPrefer:
		return &preferTransport{
			secure: t.secure(mode),
			plain:  t.cleartext(),
			addr:   addr,
		}, nil

	case TLSMutual:
		if t.tls == nil || (len(t.tls.Certificates) == 0 && t.tls.GetClientCertificate == nil) {
			return nil, ErrMutualTLSCertificate
		}
		return t.secure(mode), nil

	case TLSRequire, TLSVerify:
		return t.secure(mode), nil

	default:
		return nil, ErrInvalidTLSMode
	}
}

// Returns a transport for connections without TLS.
func (t *transportConfig) cleartext() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Protocols = new(http.Protocols)
	if t.http1 {
		transport.Protocols.SetHTTP1(true)
	} else {
		transport.Protocols.SetUnencryptedHTTP2(true)
	}
	return transport
}

// Returns a transport for connections with TLS in the mode. The certificate of the
// server is verified in the verify and mutual modes only.
func (t *transportConfig) secure(mode TLSMode) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetHTTP1(true)
	if !t.http1 {
		transport.Protocols.SetHTTP2(true)
	}

	transport.TLSClientConfig = t.secureConfig(mode)
	return transport
}

// Returns the TLS configuration of connections in the mode.
func (t *transportConfig) secureConfig(mode TLSMode) *tls.Config {
	cfg := &tls.Config{}
	if t.tls != nil {
		cfg = t.tls.Clone()
	}

	if cfg.MinVersion < tls.VersionTLS13 {
		cfg.MinVersion = tls.VersionTLS13
	}

	// The prefer and require modes encrypt the connection without verifying the server.
	cfg.InsecureSkipVerify = mode == TLSPrefer || mode == TLSRequire
	return cfg
}

// preferTransport sends requests with TLS if the server supports it, and in cleartext
// if it does not. The first request probes the server with a TLS handshake: if the
// server replies with something other than TLS, as a cleartext server does, every
// request is sent in cleartext; if the handshake succeeds, every request is sent over
// TLS. A probe that fails for another reason, such as a refused connection or a server
// that rejects the client's certificate, returns the error and is tried again on the
// next request.
type preferTransport struct {
	secure *http.Transport
	plain  *http.Transport
	addr   string

	mu     sync.Mutex
	scheme string // the scheme of the server once it is probed, https or http
}

func (p *preferTransport) RoundTrip(req *http.Request) (_ *http.Response, err error) {
	var scheme string
	if scheme, err = p.probe(req.Context()); err != nil {
		return nil, err
	}

	if scheme == "https" {
		return p.secure.RoundTrip(req)
	}

	// The request is cloned because a RoundTripper must not modify it.
	req = req.Clone(req.Context())
	req.URL.Scheme = "http"
	return p.plain.RoundTrip(req)
}

// CloseIdleConnections closes the idle connections of both transports, so that the
// transport can be used with http.Client.CloseIdleConnections.
func (p *preferTransport) CloseIdleConnections() {
	p.secure.CloseIdleConnections()
	p.plain.CloseIdleConnections()
}

// Returns the scheme of the server, probing it with a TLS handshake the first time.
func (p *preferTransport) probe(ctx context.Context) (_ string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.scheme != "" {
		return p.scheme, nil
	}

	var conn net.Conn
	dialer := &net.Dialer{}
	if conn, err = dialer.DialContext(ctx, "tcp", p.addr); err != nil {
		return "", err
	}
	defer conn.Close()

	cfg := p.secure.TLSClientConfig.Clone()
	if cfg.ServerName == "" {
		cfg.ServerName, _, _ = net.SplitHostPort(p.addr)
	}

	// A cleartext server replies to the handshake with an HTTP error, which is not a
	// TLS record.
	var recordErr tls.RecordHeaderError
	switch err = tls.Client(conn, cfg).HandshakeContext(ctx); {
	case err == nil:
		p.scheme = "https"
	case errors.As(err, &recordErr):
		p.scheme = "http"
	default:
		return "", err
	}
	return p.scheme, nil
}
