package config

import (
	"errors"
	"io/fs"
	"os"

	"go.rtnl.ai/confire"
	"go.rtnl.ai/honu/pkg/certs"
)

// TLSConfig configures TLS for the server. If no certificate chain is configured, the
// server serves HTTP/1.1 and HTTP/2 without TLS.
//
// The chain is a single PEM file with the leaf certificate, any intermediate CA
// certificates, the root CA certificate, and the private key of the leaf, in that order
// (see the certs package). A replica uses its certificate both to serve and to connect
// to its peers, so the leaf must be valid for server and client authentication.
type TLSConfig struct {
	ChainPath     string `split_words:"true" desc:"path to the PEM file with the leaf certificate, intermediate CA certificates, root CA certificate, and private key, in that order; if unset the server does not use TLS"`
	VerifyClients bool   `split_words:"true" default:"false" desc:"if true, clients must present a certificate issued by the CA in the certificate chain"`
}

// Enabled reports whether the server serves TLS.
func (c TLSConfig) Enabled() bool {
	return c.ChainPath != ""
}

// Validate is called by Config.Validate, which confire calls when the configuration
// is loaded (see Config.Validate for why confire does not call it directly). If a
// chain path is set, the file must exist and contain a valid certificate chain, so
// that a replica with a missing or invalid certificate refuses to start before it
// opens its store or starts any other subsystem. Client certificates can only be
// verified when TLS is enabled.
//
// The errors wrap the underlying file or certs error, so callers can check for them
// with errors.Is, e.g. certs.ErrExpired.
func (c TLSConfig) Validate() error {
	if !c.Enabled() {
		if c.VerifyClients {
			return confire.Invalid("tls", "verifyClients", "requires a certificate chain to verify client certificates against")
		}
		return nil
	}

	info, err := os.Stat(c.ChainPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return confire.Wrap("tls", "chainPath", "file %s does not exist", err, c.ChainPath)
	case err != nil:
		return confire.Wrap("tls", "chainPath", "could not access %s: %s", err, c.ChainPath, err)
	case info.IsDir():
		return confire.Invalid("tls", "chainPath", "%s is a directory, not a certificate chain file", c.ChainPath)
	}

	if _, err = certs.Load(c.ChainPath); err != nil {
		return confire.Wrap("tls", "chainPath", "%s is not a valid certificate chain: %s", err, c.ChainPath, err)
	}
	return nil
}
