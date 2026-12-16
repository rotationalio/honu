package client_test

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/x/dsn"
)

// Each TLS mode connects to a cleartext server, a TLS server whose certificate is
// issued by a CA the client trusts, a TLS server whose certificate is valid but not for
// the hostname the client connects to, and a TLS server that verifies its clients, as
// documented by TLSMode. The client speaks HTTP/2 to every server it connects to, and
// HTTP/1.1 with WithHTTP1.
func TestTLSModes(t *testing.T) {
	ca := certstest.NewCA(t, 1)
	serverCert, clientCert := ca.Issue(t), ca.Issue(t)
	otherHost := ca.Issue(t, otherHostname)

	cleartext, cleartextProto := newProtoServer(t, nil)
	secure, secureProto := newProtoServer(t, &tls.Config{Certificates: []tls.Certificate{serverCert.TLSCertificate()}})
	wrongHost, wrongHostProto := newProtoServer(t, &tls.Config{Certificates: []tls.Certificate{otherHost.TLSCertificate()}})
	mtls, mtlsProto := newProtoServer(t, &tls.Config{
		Certificates: []tls.Certificate{serverCert.TLSCertificate()},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    serverCert.RootPool(),
	})

	roots := client.WithRootCAs(serverCert.RootPool())
	clientCertificate := client.WithClientCertificate(clientCert.TLSCertificate())

	tests := []struct {
		name  string
		mode  client.TLSMode
		srv   *httptest.Server
		proto *int
		opts  []client.ClientOption
		ok    bool
	}{
		{name: "DisableCleartext", mode: client.TLSDisable, srv: cleartext, proto: cleartextProto, ok: true},
		{name: "DisableTLS", mode: client.TLSDisable, srv: secure, proto: secureProto, ok: false},
		{name: "PreferCleartext", mode: client.TLSPrefer, srv: cleartext, proto: cleartextProto, ok: true},
		{name: "PreferTLS", mode: client.TLSPrefer, srv: secure, proto: secureProto, ok: true},
		{name: "PreferWrongHost", mode: client.TLSPrefer, srv: wrongHost, proto: wrongHostProto, ok: true},
		{name: "PreferMutualWithCertificate", mode: client.TLSPrefer, srv: mtls, proto: mtlsProto, opts: []client.ClientOption{clientCertificate}, ok: true},
		{name: "PreferMutualNoCertificate", mode: client.TLSPrefer, srv: mtls, proto: mtlsProto, ok: false},
		{name: "RequireCleartext", mode: client.TLSRequire, srv: cleartext, proto: cleartextProto, ok: false},
		{name: "RequireTLS", mode: client.TLSRequire, srv: secure, proto: secureProto, ok: true},
		{name: "RequireUntrusted", mode: client.TLSRequire, srv: secure, proto: secureProto, opts: []client.ClientOption{client.WithRootCAs(x509.NewCertPool())}, ok: true},
		{name: "RequireWrongHost", mode: client.TLSRequire, srv: wrongHost, proto: wrongHostProto, ok: true},
		{name: "VerifyCleartext", mode: client.TLSVerify, srv: cleartext, proto: cleartextProto, opts: []client.ClientOption{roots}, ok: false},
		{name: "VerifyTLS", mode: client.TLSVerify, srv: secure, proto: secureProto, opts: []client.ClientOption{roots}, ok: true},
		{name: "VerifyTLSConfig", mode: client.TLSVerify, srv: secure, proto: secureProto, opts: []client.ClientOption{client.WithTLSConfig(&tls.Config{RootCAs: serverCert.RootPool()})}, ok: true},
		{name: "VerifySkipVerifyConfig", mode: client.TLSVerify, srv: secure, proto: secureProto, opts: []client.ClientOption{client.WithTLSConfig(&tls.Config{InsecureSkipVerify: true})}, ok: false},
		{name: "VerifySystemRoots", mode: client.TLSVerify, srv: secure, proto: secureProto, ok: false},
		{name: "VerifyWrongHost", mode: client.TLSVerify, srv: wrongHost, proto: wrongHostProto, opts: []client.ClientOption{roots}, ok: false},
		{name: "VerifyMutualNoCertificate", mode: client.TLSVerify, srv: mtls, proto: mtlsProto, opts: []client.ClientOption{roots}, ok: false},
		{name: "MutualTLS", mode: client.TLSMutual, srv: mtls, proto: mtlsProto, opts: []client.ClientOption{roots, clientCertificate}, ok: true},
		{name: "MutualChain", mode: client.TLSMutual, srv: mtls, proto: mtlsProto, opts: []client.ClientOption{client.WithCertificateChain(clientCert.WriteFile(t))}, ok: true},
		{name: "MutualOtherCA", mode: client.TLSMutual, srv: mtls, proto: mtlsProto, opts: []client.ClientOption{roots, client.WithClientCertificate(certstest.NewCA(t, 0).Issue(t).TLSCertificate())}, ok: false},
		{name: "MutualWrongHost", mode: client.TLSMutual, srv: wrongHost, proto: wrongHostProto, opts: []client.ClientOption{roots, clientCertificate}, ok: false},
	}

	for _, tc := range tests {
		for _, http1 := range []bool{false, true} {
			name, opts, expected := tc.name, tc.opts, 2
			if http1 {
				name, opts, expected = name+"/HTTP1", append(append([]client.ClientOption{}, opts...), client.WithHTTP1()), 1
			}

			t.Run(name, func(t *testing.T) {
				cli, err := client.New(dsnFor(tc.srv, tc.mode), opts...)
				require.NoError(t, err, "could not create the client")

				*tc.proto = 0
				_, err = cli.Status(t.Context())
				if !tc.ok {
					require.Error(t, err, "expected the %s mode not to connect", tc.mode)
					return
				}

				require.NoError(t, err, "expected the %s mode to connect", tc.mode)
				require.Equal(t, expected, *tc.proto, "expected the client to speak HTTP/%d", expected)
			})
		}
	}
}

// The prefer mode probes the server once and sends every request after the probe in
// the scheme that the server supports: the client opens one connection for the probe
// and one HTTP/2 connection that every request shares.
func TestTLSPreferProbesOnce(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(&api.StatusReply{Status: "ok"})
	}))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	cli, err := client.New(dsnFor(srv, client.TLSPrefer))
	require.NoError(t, err, "could not create the client")

	for range 3 {
		_, err = cli.Status(t.Context())
		require.NoError(t, err, "expected the prefer mode to fall back to cleartext")
	}
	require.Equal(t, int32(2), conns.Load(), "expected one connection for the probe and one for every request")
}

// A request that takes longer than the timeout fails, and without a timeout it waits
// for the server.
func TestTimeoutEnforced(t *testing.T) {
	srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(200 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(&api.StatusReply{Status: "ok"})
	}))

	slow, err := client.New(dsnFor(srv, client.TLSDisable) + "&timeout=50ms")
	require.NoError(t, err, "could not create the client with a timeout")
	_, err = slow.Status(t.Context())
	require.Error(t, err, "expected a request longer than the timeout to fail")

	patient, err := client.New(dsnFor(srv, client.TLSDisable))
	require.NoError(t, err, "could not create the client without a timeout")
	_, err = patient.Status(t.Context())
	require.NoError(t, err, "expected a client without a timeout to wait for the server")
}

// Every connection with TLS uses TLS 1.3 or later, whatever the TLS configuration.
func TestTLSMinimumVersion(t *testing.T) {
	chain := certstest.NewCA(t, 0).Issue(t)
	tls12, _ := newProtoServer(t, &tls.Config{
		Certificates: []tls.Certificate{chain.TLSCertificate()},
		MaxVersion:   tls.VersionTLS12,
	})

	tests := []struct {
		name string
		mode client.TLSMode
		opts []client.ClientOption
	}{
		{name: "Prefer", mode: client.TLSPrefer},
		{name: "Require", mode: client.TLSRequire},
		{name: "Verify", mode: client.TLSVerify, opts: []client.ClientOption{client.WithRootCAs(chain.RootPool())}},
		{name: "VerifyTLS12Config", mode: client.TLSVerify, opts: []client.ClientOption{client.WithTLSConfig(&tls.Config{RootCAs: chain.RootPool(), MinVersion: tls.VersionTLS12})}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cli, err := client.New(dsnFor(tls12, tc.mode), tc.opts...)
			require.NoError(t, err, "could not create the client")

			_, err = cli.Status(t.Context())
			require.Error(t, err, "expected the client not to connect to a TLS 1.2 server")
		})
	}
}

func TestNewErrors(t *testing.T) {
	chain := certstest.NewCA(t, 0).Issue(t)

	tests := []struct {
		name  string
		uri   string
		opts  []client.ClientOption
		err   error
		cause error // the error of the dsn package, if the DSN could not be parsed
	}{
		{name: "HTTPScheme", uri: "http://localhost:3264", err: client.ErrInvalidDSN},
		{name: "OtherProvider", uri: "postgres://localhost:5432/ducks", err: client.ErrInvalidDSN},
		{name: "NoScheme", uri: "localhost:3264", err: client.ErrInvalidDSN},
		{name: "Empty", uri: "", err: client.ErrInvalidDSN},
		{name: "NoHost", uri: "honu://:3264", err: client.ErrInvalidDSN},
		{name: "NoHostOrPath", uri: "honu://", err: client.ErrInvalidDSN},
		{name: "PathWithoutHost", uri: "honu:///ducks", err: client.ErrInvalidDSN},
		{name: "Malformed", uri: "honu://local host:3264", err: client.ErrInvalidDSN},
		{name: "MalformedWithPassword", uri: "honu://admin:secret@local host:3264", err: client.ErrInvalidDSN},
		{name: "InvalidPort", uri: "honu://localhost:99999", err: client.ErrInvalidDSN, cause: dsn.ErrCannotParsePort},
		{name: "InvalidPortWithPassword", uri: "honu://admin:secret@localhost:99999", err: client.ErrInvalidDSN, cause: dsn.ErrCannotParsePort},
		{name: "Driver", uri: "honu+grpc://localhost:3264", err: client.ErrUnknownDriver},
		{name: "InvalidTLSMode", uri: "honu://localhost:3264?tlsmode=always", err: client.ErrInvalidTLSMode},
		{name: "TLSDisabled", uri: "honu://localhost:3264?tlsmode=disable", opts: []client.ClientOption{client.WithRootCAs(chain.RootPool())}, err: client.ErrTLSDisabled},
		{name: "MutualNoCertificate", uri: "honu://localhost:3264?tlsmode=mutual", opts: []client.ClientOption{client.WithRootCAs(chain.RootPool())}, err: client.ErrMutualTLSCertificate},
		{name: "MutualNoTLSOptions", uri: "honu://localhost:3264?tlsmode=mutual", err: client.ErrMutualTLSCertificate},
		{name: "ClientWithTransport", uri: "honu://localhost:3264", opts: []client.ClientOption{client.WithClient(&http.Client{}), client.WithHTTP1()}, err: client.ErrClientTransport},
		{name: "MissingChain", uri: "honu://localhost:3264", opts: []client.ClientOption{client.WithCertificateChain("testdata/missing.pem")}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cli, err := client.New(tc.uri, tc.opts...)
			require.Error(t, err, "expected the client not to be created")
			require.Nil(t, cli, "expected no client with an error")
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected the error of the invalid configuration")
			}
			if tc.cause != nil {
				require.ErrorIs(t, err, tc.cause, "expected the error of the dsn package to be wrapped")
			}
			require.NotContains(t, err.Error(), "secret", "expected the error not to include the password of the dsn")
		})
	}
}

// Issues a certificate that is valid for another hostname than the test servers.
func otherHostname(cert *x509.Certificate) {
	cert.DNSNames = []string{"honu.example.com"}
	cert.IPAddresses = nil
}

// Returns the DSN of a test server with the TLS mode, which names the reef database.
func dsnFor(srv *httptest.Server, mode client.TLSMode) string {
	u, _ := url.Parse(srv.URL)
	return "honu://" + u.Host + "/reef?tlsmode=" + string(mode)
}

// Starts a test server that, like the Honu server, accepts HTTP/1.1 and HTTP/2, in
// cleartext (with prior knowledge) or over TLS if a TLS configuration is given. The
// server is closed when the test ends.
func newServer(t *testing.T, tlsConf *tls.Config, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetHTTP2(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)

	if tlsConf != nil {
		srv.EnableHTTP2 = true
		srv.TLS = tlsConf
		srv.StartTLS()
	} else {
		srv.Start()
	}

	t.Cleanup(srv.Close)
	return srv
}

// Starts a test server (see newServer) that replies to every request with a status
// reply and records the HTTP major version of the last request.
func newProtoServer(t *testing.T, tlsConf *tls.Config) (*httptest.Server, *int) {
	t.Helper()
	proto := new(int)
	srv := newServer(t, tlsConf, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*proto = r.ProtoMajor
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(&api.StatusReply{Status: "ok"})
	}))
	return srv, proto
}
