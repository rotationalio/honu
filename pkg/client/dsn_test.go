package client

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A DSN is parsed into the endpoint and TLS mode of the client, with the default port
// and TLS mode when the DSN does not set them.
func TestParseDSN(t *testing.T) {
	tests := []struct {
		uri      string
		endpoint string
		mode     TLSMode
	}{
		{uri: "honu://localhost", endpoint: "https://localhost:3264", mode: TLSPrefer},
		{uri: "honu://localhost:3264", endpoint: "https://localhost:3264", mode: TLSPrefer},
		{uri: "honu://localhost:3264/", endpoint: "https://localhost:3264", mode: TLSPrefer},
		{uri: "honu://db.example.com:443/ducks?tlsmode=verify", endpoint: "https://db.example.com:443", mode: TLSVerify},
		{uri: "honu://localhost?tlsmode=disable", endpoint: "http://localhost:3264", mode: TLSDisable},
		{uri: "honu://localhost?TLSMODE=Require", endpoint: "https://localhost:3264", mode: TLSRequire},
		{uri: "honu://admin:secret@10.0.0.1:3264?tlsmode=prefer", endpoint: "https://10.0.0.1:3264", mode: TLSPrefer},
		{uri: "honu://[::1]:3264?tlsmode=disable", endpoint: "http://[::1]:3264", mode: TLSDisable},
		{uri: "honu://localhost:3264?tlsmode=verify", endpoint: "https://localhost:3264", mode: TLSVerify},
		{uri: "honu://localhost?tlsmode=disable&timeout=30s", endpoint: "http://localhost:3264", mode: TLSDisable},
		{uri: "honudb://localhost:3264", endpoint: "https://localhost:3264", mode: TLSPrefer},
		{uri: "HONU://localhost?tlsmode=disable", endpoint: "http://localhost:3264", mode: TLSDisable},
		{uri: "HonuDB://localhost:443?tlsmode=verify", endpoint: "https://localhost:443", mode: TLSVerify},
	}

	for _, tc := range tests {
		t.Run(tc.uri, func(t *testing.T) {
			cli, err := New(tc.uri)
			require.NoError(t, err, "expected the dsn to be parsed")

			c := cli.(*APIv1)
			require.Equal(t, tc.endpoint, c.endpoint.String(), "expected the endpoint of the dsn")
			require.Equal(t, tc.mode, c.tlsMode, "expected the tls mode of the dsn")
		})
	}
}

func TestParseTLSMode(t *testing.T) {
	for _, value := range []string{"disable", "prefer", "require", "verify", "mutual", "VERIFY", " mutual "} {
		_, err := ParseTLSMode(value)
		require.NoError(t, err, "expected %q to be a tls mode", value)
	}

	for _, value := range []string{"", "allow", "verify-full", "true"} {
		_, err := ParseTLSMode(value)
		require.ErrorIs(t, err, ErrInvalidTLSMode, "expected %q not to be a tls mode", value)
	}
}

// The client has no timeout by default; the timeout option of the DSN sets one, and
// WithTimeout takes precedence over it.
func TestTimeout(t *testing.T) {
	tests := []struct {
		name     string
		uri      string
		opts     []ClientOption
		expected time.Duration
	}{
		{name: "Default", uri: "honu://localhost", expected: 0},
		{name: "DSN", uri: "honu://localhost?timeout=30s", expected: 30 * time.Second},
		{name: "DSNCompound", uri: "honu://localhost?timeout=1m30s", expected: 90 * time.Second},
		{name: "DSNZero", uri: "honu://localhost?timeout=0s", expected: 0},
		{name: "DSNUpperCase", uri: "honu://localhost?TIMEOUT=10s", expected: 10 * time.Second},
		{name: "Option", uri: "honu://localhost", opts: []ClientOption{WithTimeout(5 * time.Second)}, expected: 5 * time.Second},
		{name: "OptionWins", uri: "honu://localhost?timeout=30s", opts: []ClientOption{WithTimeout(5 * time.Second)}, expected: 5 * time.Second},
		{name: "OptionDisables", uri: "honu://localhost?timeout=30s", opts: []ClientOption{WithTimeout(0)}, expected: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cli, err := New(tc.uri, tc.opts...)
			require.NoError(t, err, "expected the client to be created")
			require.Equal(t, tc.expected, cli.(*APIv1).client.Timeout, "expected the timeout of the http client")
		})
	}

	t.Run("Invalid", func(t *testing.T) {
		tests := []struct {
			name string
			uri  string
			opts []ClientOption
			err  error
		}{
			{name: "DSNNotADuration", uri: "honu://localhost?timeout=soon", err: ErrInvalidTimeout},
			{name: "DSNNoUnit", uri: "honu://localhost?timeout=30", err: ErrInvalidTimeout},
			{name: "DSNNegative", uri: "honu://localhost?timeout=-1s", err: ErrInvalidTimeout},
			{name: "OptionNegative", uri: "honu://localhost", opts: []ClientOption{WithTimeout(-time.Second)}, err: ErrInvalidTimeout},
			{name: "DSNWithClient", uri: "honu://localhost?timeout=30s", opts: []ClientOption{WithClient(&http.Client{})}, err: ErrClientTransport},
			{name: "OptionWithClient", uri: "honu://localhost", opts: []ClientOption{WithClient(&http.Client{}), WithTimeout(time.Second)}, err: ErrClientTransport},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				_, err := New(tc.uri, tc.opts...)
				require.ErrorIs(t, err, tc.err, "expected the timeout to be rejected")
			})
		}
	})
}

// The path of a DSN names the database of the client, which is kept in its canonical
// form. A DSN without a path has no database, and a path that is not a valid database
// name is an invalid DSN.
func TestDSNDatabase(t *testing.T) {
	tests := []struct {
		uri      string
		database string
	}{
		{uri: "honu://localhost", database: ""},
		{uri: "honu://localhost/", database: ""},
		{uri: "honu://localhost/reef", database: "reef"},
		{uri: "honu://localhost:3264/REEF?tlsmode=disable", database: "reef"},
		{uri: "honu://localhost/Cafe%CC%81", database: "café"},
	}

	for _, tc := range tests {
		t.Run(tc.uri, func(t *testing.T) {
			cli, err := New(tc.uri)
			require.NoError(t, err, "expected the dsn to be parsed")
			require.Equal(t, tc.database, cli.(*APIv1).database, "expected the canonical name of the database in the dsn")
		})
	}

	for _, uri := range []string{"honu://localhost/two%20words", "honu://localhost/reef/ducks", "honu://localhost/-reef"} {
		t.Run(uri, func(t *testing.T) {
			_, err := New(uri)
			require.ErrorIs(t, err, ErrInvalidDSN, "expected a path that is not a database name to be rejected")
		})
	}
}
