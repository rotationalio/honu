package server

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/certs"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/config"
)

// Without TLS, the server accepts HTTP/1.1 and cleartext HTTP/2 with prior knowledge.
func TestProtocolsCleartext(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)
	require.True(t, strings.HasPrefix(srv.URL(), "http://"), "expected an http URL when TLS is disabled")

	tests := []struct {
		name    string
		version int
	}{
		{"HTTP/1.1", 1},
		{"HTTP/2", 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := newClient(t, nil, tc.version).Get(srv.URL() + "/v1/status")
			require.NoError(t, err, "expected the server to accept %s without TLS", tc.name)
			rep.Body.Close()
			require.Equal(t, http.StatusOK, rep.StatusCode, "expected the status request to succeed")
			require.Equal(t, tc.version, rep.ProtoMajor, "expected the response to use %s", tc.name)
		})
	}
}

// With TLS, the server accepts HTTP/1.1 and HTTP/2 negotiated with ALPN, and only
// TLS 1.3.
func TestProtocolsTLS(t *testing.T) {
	chain := certstest.NewCA(t, 1).Issue(t)
	srv, _ := newServer(t, withTLS(chain.WriteFile(t), false))
	serveWith(t, srv, newClient(t, &tls.Config{RootCAs: chain.RootPool()}, 2))
	require.True(t, strings.HasPrefix(srv.URL(), "https://"), "expected an https URL when TLS is enabled")

	tests := []struct {
		name    string
		version int
	}{
		{"HTTP/1.1", 1},
		{"HTTP/2", 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := newClient(t, &tls.Config{RootCAs: chain.RootPool()}, tc.version).Get(srv.URL() + "/v1/status")
			require.NoError(t, err, "expected the server to accept %s over TLS", tc.name)
			rep.Body.Close()
			require.Equal(t, http.StatusOK, rep.StatusCode, "expected the status request to succeed")
			require.Equal(t, tc.version, rep.ProtoMajor, "expected the response to use %s", tc.name)
			require.Equal(t, uint16(tls.VersionTLS13), rep.TLS.Version, "expected the connection to use TLS 1.3")
		})
	}

	t.Run("TLS1.2", func(t *testing.T) {
		client := newClient(t, &tls.Config{RootCAs: chain.RootPool(), MaxVersion: tls.VersionTLS12}, 2)
		_, err := client.Get(srv.URL() + "/v1/status")
		require.ErrorContains(t, err, "protocol version", "expected a client limited to TLS 1.2 to be refused")
	})

	t.Run("UntrustedServer", func(t *testing.T) {
		_, err := newClient(t, &tls.Config{}, 2).Get(srv.URL() + "/v1/status")
		var verr *tls.CertificateVerificationError
		require.ErrorAs(t, err, &verr, "expected a client that does not trust the server's CA to refuse the connection")
	})
}

// With client verification, the server refuses clients that do not present a
// certificate issued by its CA that is valid for client authentication.
func TestVerifyClients(t *testing.T) {
	ca := certstest.NewCA(t, 1)
	chain := ca.Issue(t)
	srv, _ := newServer(t, withTLS(chain.WriteFile(t), true))

	clientConfig := func(cert *certstest.Chain) *tls.Config {
		conf := &tls.Config{RootCAs: chain.RootPool()}
		if cert != nil {
			conf.Certificates = []tls.Certificate{cert.TLSCertificate()}
		}
		return conf
	}

	serveWith(t, srv, newClient(t, clientConfig(ca.Issue(t)), 2))

	tests := []struct {
		name  string
		cert  *certstest.Chain
		valid bool
	}{
		{"SameCA", ca.Issue(t), true},
		{"NoCertificate", nil, false},
		{"OtherCA", certstest.NewCA(t, 1).Issue(t), false},
		{"ServerAuthOnly", ca.Issue(t, certstest.ExtKeyUsage(x509.ExtKeyUsageServerAuth)), false},
		{"Expired", ca.Issue(t, certstest.Expired()), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := newClient(t, clientConfig(tc.cert), 2).Get(srv.URL() + "/v1/status")
			if !tc.valid {
				// With TLS 1.3 the client finishes its side of the handshake before the
				// server checks its certificate, so depending on timing the client sees
				// the server's TLS alert or a closed connection when it sends the
				// request. Either way the request fails; SameCA shows that it is the
				// certificate that is refused.
				require.Error(t, err, "expected the server to refuse the client certificate")
				require.Nil(t, rep, "expected no response without a valid client certificate")
				return
			}

			require.NoError(t, err, "expected a client certificate from the server's CA to be accepted")
			rep.Body.Close()
			require.Equal(t, http.StatusOK, rep.StatusCode, "expected the status request to succeed")
			require.Len(t, rep.TLS.PeerCertificates, 2, "expected the server to send its leaf and intermediate")
		})
	}
}

// A server whose certificate chain cannot be loaded refuses to start, and does not
// open its store.
func TestNewTLSErrors(t *testing.T) {
	ca := certstest.NewCA(t, 0)
	tests := []struct {
		name string
		path string
		err  error
	}{
		{"Missing", filepath.Join(t.TempDir(), "missing.pem"), os.ErrNotExist},
		{"Expired", ca.Issue(t, certstest.Expired()).WriteFile(t), certs.ErrExpired},
		{"MissingKey", certstest.WriteFile(t, certstest.Encode(ca.Issue(t).Blocks(t)[:2]...)), certs.ErrMissingKey},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			conf := testConfig(t, withTLS(tc.path, false))
			srv, err := New(&conf)
			require.ErrorIs(t, err, tc.err, "expected the certificate chain error to be returned")
			require.ErrorContains(t, err, tc.path, "expected the error to name the chain file")
			require.Nil(t, srv, "expected no server when the certificate chain cannot be loaded")

			_, err = os.Stat(filepath.Dir(systemPath(conf.Store.DataDir)))
			require.ErrorIs(t, err, os.ErrNotExist, "expected the store not to be opened when TLS cannot be configured")
		})
	}
}

// Configures the server to use TLS with the certificate chain file.
func withTLS(path string, verifyClients bool) func(*config.Config) {
	return func(conf *config.Config) {
		conf.TLS = config.TLSConfig{ChainPath: path, VerifyClients: verifyClients}
	}
}

// Returns a client that only speaks the HTTP major version: 1 for HTTP/1.1 and 2 for
// HTTP/2, which is cleartext with prior knowledge if tlsConf is nil and negotiated
// with ALPN otherwise.
//
// tlsConf is cloned, because a transport that speaks HTTP/2 adds "h2" to the
// NextProtos of its TLS config, so an HTTP/1.1 client that shared the config would
// negotiate HTTP/2 with the server and then fail to read its reply.
func newClient(t *testing.T, tlsConf *tls.Config, version int) *http.Client {
	t.Helper()
	if tlsConf != nil {
		tlsConf = tlsConf.Clone()
	}

	protocols := new(http.Protocols)
	switch {
	case version == 1:
		protocols.SetHTTP1(true)
	case tlsConf == nil:
		protocols.SetUnencryptedHTTP2(true)
	default:
		protocols.SetHTTP2(true)
	}

	transport := &http.Transport{Protocols: protocols, TLSClientConfig: tlsConf}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: waitTimeout}
}
