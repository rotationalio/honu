package client

import (
	"fmt"
	"strings"
	"time"

	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/x/dsn"
)

// The client connects to a Honu replica described by a DSN in the form:
//
//	honu[+driver]://[username[:password]@]host[:port][/db][?option=value&...]
//
// The provider is case-insensitive, and honudb is an alias of honu (see dsn.DSN.IsProvider).
// The port defaults to 3264, the default port of the Honu server. The username and
// password authenticate the client with the replica: the client exchanges them for a
// token on its first request and refreshes the token as it expires (see authTransport).
// A DSN without a username sends no credentials. Credentials are sent in cleartext unless
// the connection uses TLS, and the default tlsmode, prefer, does not require TLS, so a DSN
// with a password should set tlsmode to verify or mutual (see the Authentication section
// of the client documentation). The driver is reserved for later use;
// a DSN with a driver is rejected so that drivers can be added without changing the
// meaning of an existing DSN.
//
// The tlsmode option (see TLSMode) configures TLS, and defaults to prefer. The
// tlschain, tlscert, tlskey, and tlscacert options locate the certificates of the
// client (see OptionTLSChain). The timeout option, a duration such as 30s, limits the
// time of each request (see WithTimeout).
const (
	DefaultPort    uint16 = 3264
	OptionTLSMode         = "tlsmode"
	OptionTimeout         = "timeout"
	DefaultTLSMode        = TLSPrefer
)

// TLSMode configures how the client uses TLS to connect to the server.
type TLSMode string

const (
	// TLSDisable connects in cleartext, without TLS.
	TLSDisable TLSMode = "disable"

	// TLSPrefer connects with TLS if the server supports it, and in cleartext if it
	// does not. As with TLSRequire, the certificate of the server is not verified.
	TLSPrefer TLSMode = "prefer"

	// TLSRequire connects with TLS and fails if the server does not support it. The
	// connection is encrypted but the certificate of the server is not verified, so it
	// does not protect against an attacker that impersonates the server.
	TLSRequire TLSMode = "require"

	// TLSVerify connects with TLS and verifies that the certificate of the server is
	// issued by a trusted certificate authority (see WithRootCAs) for its hostname.
	TLSVerify TLSMode = "verify"

	// TLSMutual connects as TLSVerify does and presents a client certificate, for a
	// server that verifies its clients (mTLS). A client certificate is required (see
	// WithClientCertificate and WithCertificateChain).
	TLSMutual TLSMode = "mutual"
)

// ParseTLSMode parses the value of the tlsmode option, which is case-insensitive.
func ParseTLSMode(value string) (TLSMode, error) {
	switch mode := TLSMode(strings.ToLower(strings.TrimSpace(value))); mode {
	case TLSDisable, TLSPrefer, TLSRequire, TLSVerify, TLSMutual:
		return mode, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidTLSMode, value)
	}
}

// Checks that the DSN can be used to connect to a replica.
func checkDSN(d *dsn.DSN) (err error) {
	if d == nil || !d.IsProvider(dsn.Honu) || d.Host == "" {
		return ErrInvalidDSN
	}

	if d.Driver != "" {
		return fmt.Errorf("%w: %q", ErrUnknownDriver, d.Driver)
	}

	// The path of the DSN is the name of its database, if it has one.
	if d.Path != "" {
		if err = metadata.ValidateName(d.Path); err != nil {
			return fmt.Errorf("%w: database %q: %w", ErrInvalidDSN, d.Path, err)
		}
	}

	var mode TLSMode
	if mode, err = tlsMode(d); err != nil {
		return err
	}

	files := dsnCertFiles(d)
	if err = files.check(); err != nil {
		return err
	}

	if mode == TLSDisable && !files.empty() {
		return ErrTLSDisabled
	}

	if _, err = timeout(d); err != nil {
		return err
	}
	return nil
}

// Returns the TLS mode of the DSN, or the default mode if it has no tlsmode option.
func tlsMode(d *dsn.DSN) (TLSMode, error) {
	if value, ok := d.Options.Get(OptionTLSMode); ok {
		return ParseTLSMode(value)
	}
	return DefaultTLSMode, nil
}

// Returns the timeout of the DSN, or zero (no timeout) if it has no timeout option.
func timeout(d *dsn.DSN) (_ time.Duration, err error) {
	if _, ok := d.Options.Get(OptionTimeout); !ok {
		return 0, nil
	}

	var value time.Duration
	if value, err = d.Options.Duration(OptionTimeout); err != nil || value < 0 {
		raw, _ := d.Options.Get(OptionTimeout)
		return 0, fmt.Errorf("%w: %q", ErrInvalidTimeout, raw)
	}
	return value, nil
}

// Returns the port of the DSN, or the default port if it has none.
func port(d *dsn.DSN) uint16 {
	if d.Port == 0 {
		return DefaultPort
	}
	return d.Port
}
