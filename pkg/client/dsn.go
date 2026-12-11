package client

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.rtnl.ai/x/dsn"
)

// The client connects to a Honu replica described by a DSN in the form:
//
//	honu[+driver]://[username[:password]@]host[:port][/db][?option=value&...]
//
// The port defaults to 3264, the default port of the Honu server. The username,
// password, database, and driver are reserved for later use (authentication is added in
// sc-42038); a DSN with a driver is rejected so that drivers can be added without
// changing the meaning of an existing DSN.
//
// The tlsmode option (see TLSMode) configures TLS, and defaults to prefer. The timeout
// option, a duration such as 30s, limits the time of each request (see WithTimeout).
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

// ParseDSN parses a Honu DSN and checks that it can be used to connect to a replica.
//
// dsn.Parse requires a path, so a DSN without one, such as honu://localhost:3264, is
// given the root path before it is parsed.
//
// TODO(sc-42078): remove ParseDSN once go.rtnl.ai/x/dsn parses a DSN without a path,
// and have New call dsn.Parse and checkDSN directly.
func ParseDSN(uri string) (_ *dsn.DSN, err error) {
	var u *url.URL
	if u, err = url.Parse(uri); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidDSN, err)
	}

	if u.Path == "" {
		u.Path = "/"
	}

	var d *dsn.DSN
	if d, err = dsn.Parse(u.String()); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidDSN, err)
	}

	if err = checkDSN(d); err != nil {
		return nil, err
	}
	return d, nil
}

// Checks that the DSN can be used to connect to a replica.
func checkDSN(d *dsn.DSN) (err error) {
	if d == nil || d.Provider != dsn.Honu || d.Host == "" {
		return ErrInvalidDSN
	}

	if d.Driver != "" {
		return fmt.Errorf("%w: %q", ErrUnknownDriver, d.Driver)
	}

	if _, err = tlsMode(d); err != nil {
		return err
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
