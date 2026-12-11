package server

import (
	"crypto/tls"
	"fmt"
	"net/http"

	"go.rtnl.ai/honu/pkg/certs"
	"go.rtnl.ai/honu/pkg/config"
)

// Returns the TLS configuration of the server, or nil if TLS is not enabled. The
// certificate chain is loaded and checked here, so that a server with a missing,
// malformed, or expired certificate refuses to start.
//
// Only TLS 1.3 is accepted, since every client of the server is a Honu client. When
// client verification is enabled, clients must present a certificate issued by the
// same certificate authority as the server's own certificate.
func newTLSConfig(conf config.TLSConfig) (_ *tls.Config, err error) {
	if !conf.Enabled() {
		return nil, nil
	}

	var chain *certs.Chain
	if chain, err = certs.Load(conf.ChainPath); err != nil {
		return nil, fmt.Errorf("could not load tls certificate chain %s: %w", conf.ChainPath, err)
	}

	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{chain.TLSCertificate()},
	}

	if conf.VerifyClients {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = chain.CAPool()
	}

	return cfg, nil
}

// Returns the protocols that the server accepts: HTTP/1.1 and HTTP/2, over TLS when it
// is enabled and in cleartext otherwise. Cleartext HTTP/2 requires prior knowledge: the
// client must start with HTTP/2 because the HTTP/1.1 Upgrade header is not supported.
func newProtocols() *http.Protocols {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)
	return protocols
}
