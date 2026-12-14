package client

import (
	"crypto/tls"
	"crypto/x509"
	"os"

	"go.rtnl.ai/honu/pkg/certs"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/x/dsn"
)

// The certificates of the client can be located with DSN options or environment
// variables, so that a deployed program can be configured without code changes:
//
//   - tlschain (HONU_CLIENT_TLS_CHAIN) is a certificate chain file in the format of a
//     Honu replica (see pkg/certs), as WithCertificateChain loads. The client presents
//     its leaf certificate and trusts the certificate authorities of the chain. This
//     is the preferred way to supply a client certificate.
//   - tlscert and tlskey (HONU_CLIENT_TLS_CERT and HONU_CLIENT_TLS_KEY) are a client
//     certificate and its private key as separate PEM files. They must be set
//     together, and cannot be combined with tlschain from the same source.
//   - tlscacert (HONU_CLIENT_TLS_CA_CERT) is a PEM bundle of the certificate
//     authorities that verify the server, instead of the system's. It takes the place
//     of the certificate authorities of a chain from the same source.
//
// A ClientOption takes precedence over a DSN option, which takes precedence over an
// environment variable. The certificate authorities and the client certificate are
// decided separately: each comes from the first of these that sets it, so the DSN can
// supply a client certificate while WithRootCAs supplies the certificate authorities.
// The environment variables are ignored when TLS is disabled.
const (
	OptionTLSCACert = "tlscacert"
	OptionTLSCert   = "tlscert"
	OptionTLSKey    = "tlskey"
	OptionTLSChain  = "tlschain"

	EnvTLSCACert = "HONU_CLIENT_TLS_CA_CERT"
	EnvTLSCert   = "HONU_CLIENT_TLS_CERT"
	EnvTLSKey    = "HONU_CLIENT_TLS_KEY"
	EnvTLSChain  = "HONU_CLIENT_TLS_CHAIN"
)

// The paths of the certificate files from one source: the DSN or the environment.
type certFiles struct {
	source string // the source of the paths, for error messages
	caCert string
	cert   string
	key    string
	chain  string
}

// Returns the paths of the certificate files in the options of the DSN.
func dsnCertFiles(d *dsn.DSN) certFiles {
	files := certFiles{source: "dsn"}
	files.caCert, _ = d.Options.Get(OptionTLSCACert)
	files.cert, _ = d.Options.Get(OptionTLSCert)
	files.key, _ = d.Options.Get(OptionTLSKey)
	files.chain, _ = d.Options.Get(OptionTLSChain)
	return files
}

// Returns the paths of the certificate files in the environment.
func envCertFiles() certFiles {
	return certFiles{
		source: "environment",
		caCert: os.Getenv(EnvTLSCACert),
		cert:   os.Getenv(EnvTLSCert),
		key:    os.Getenv(EnvTLSKey),
		chain:  os.Getenv(EnvTLSChain),
	}
}

// Returns true if no certificate file is set.
func (f certFiles) empty() bool {
	return f.caCert == "" && f.cert == "" && f.key == "" && f.chain == ""
}

// Checks that the certificate and key are set together, and that they are not combined
// with a chain.
func (f certFiles) check() error {
	if (f.cert == "") != (f.key == "") {
		return errors.Fmt("%w (in the %s)", ErrCertificateKeyPair, f.source)
	}

	if f.chain != "" && f.cert != "" {
		return errors.Fmt("%w (in the %s)", ErrCertificateConflict, f.source)
	}
	return nil
}

// Loads the certificate authorities if roots is true and the client certificate if
// cert is true, from the files that are set. A nil pool or certificate means that the
// files do not set it. Files that are not needed are not read.
func (f certFiles) load(roots, cert bool) (pool *x509.CertPool, certificate *tls.Certificate, err error) {
	if err = f.check(); err != nil {
		return nil, nil, err
	}

	// A chain supplies both, unless the CA bundle replaces its certificate authorities.
	if f.chain != "" && ((roots && f.caCert == "") || cert) {
		var chain *certs.Chain
		if chain, err = certs.Load(f.chain); err != nil {
			return nil, nil, errors.Fmt("could not load certificate chain %s: %w", f.chain, err)
		}

		if roots && f.caCert == "" {
			pool = chain.CAPool()
		}

		if cert {
			leaf := chain.TLSCertificate()
			certificate = &leaf
		}
	}

	if cert && f.cert != "" {
		var pair tls.Certificate
		if pair, err = tls.LoadX509KeyPair(f.cert, f.key); err != nil {
			return nil, nil, errors.Fmt("could not load client certificate %s and key %s: %w", f.cert, f.key, err)
		}
		certificate = &pair
	}

	if roots && f.caCert != "" {
		var data []byte
		if data, err = os.ReadFile(f.caCert); err != nil {
			return nil, nil, errors.Fmt("could not read CA bundle %s: %w", f.caCert, err)
		}

		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(data) {
			return nil, nil, errors.Fmt("%w: %s", ErrNoCACertificates, f.caCert)
		}
	}
	return pool, certificate, nil
}
