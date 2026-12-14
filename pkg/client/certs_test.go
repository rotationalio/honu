package client_test

import (
	"crypto/tls"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/client"
)

// The certificates of the client can be located with DSN options and environment
// variables, with ClientOptions taking precedence over the DSN and the DSN over the
// environment, separately for the certificate authorities and the client certificate.
func TestCertificateFiles(t *testing.T) {
	ca := certstest.NewCA(t, 1)
	serverCert, clientCert := ca.Issue(t), ca.Issue(t)
	otherClient := certstest.NewCA(t, 0).Issue(t)

	secure, _ := newProtoServer(t, &tls.Config{Certificates: []tls.Certificate{serverCert.TLSCertificate()}})
	cleartext, _ := newProtoServer(t, nil)
	mtls, _ := newProtoServer(t, &tls.Config{
		Certificates: []tls.Certificate{serverCert.TLSCertificate()},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    serverCert.RootPool(),
	})

	// The client certificate as a chain file and as separate certificate and key files,
	// the CA bundle that trusts the server, and files that must not connect.
	blocks := clientCert.Blocks(t)
	chainFile := clientCert.WriteFile(t)
	certFile := certstest.WriteFile(t, certstest.Encode(blocks[:len(blocks)-2]...))
	keyFile := certstest.WriteFile(t, certstest.Encode(blocks[len(blocks)-1]))
	caFile := certstest.WriteFile(t, certstest.Encode(certstest.CertBlock(serverCert.Root)))
	otherChainFile := otherClient.WriteFile(t)
	otherCAFile := certstest.WriteFile(t, certstest.Encode(certstest.CertBlock(otherClient.Root)))
	missing := "testdata/missing.pem"

	type files map[string]string

	tests := []struct {
		name string
		srv  string
		mode client.TLSMode
		dsn  files
		env  files
		opts []client.ClientOption
		ok   bool
	}{
		{name: "DSNChain", dsn: files{client.OptionTLSChain: chainFile}, ok: true},
		{name: "DSNCertAndKey", dsn: files{client.OptionTLSCACert: caFile, client.OptionTLSCert: certFile, client.OptionTLSKey: keyFile}, ok: true},
		{name: "EnvChain", env: files{client.EnvTLSChain: chainFile}, ok: true},
		{name: "EnvCertAndKey", env: files{client.EnvTLSCACert: caFile, client.EnvTLSCert: certFile, client.EnvTLSKey: keyFile}, ok: true},
		{name: "DSNOverEnv", dsn: files{client.OptionTLSChain: chainFile}, env: files{client.EnvTLSChain: otherChainFile}, ok: true},
		{name: "OptionOverDSN", dsn: files{client.OptionTLSChain: otherChainFile}, opts: []client.ClientOption{client.WithCertificateChain(chainFile)}, ok: true},
		{name: "OptionRootsDSNCertificate", dsn: files{client.OptionTLSCert: certFile, client.OptionTLSKey: keyFile}, opts: []client.ClientOption{client.WithRootCAs(serverCert.RootPool())}, ok: true},
		{name: "DSNCertificateEnvRoots", dsn: files{client.OptionTLSCert: certFile, client.OptionTLSKey: keyFile}, env: files{client.EnvTLSCACert: caFile}, ok: true},
		{name: "OptionsSkipEnvFiles", env: files{client.EnvTLSChain: missing, client.EnvTLSCACert: missing}, opts: []client.ClientOption{client.WithCertificateChain(chainFile)}, ok: true},
		{name: "CACertReplacesChainCAs", dsn: files{client.OptionTLSChain: chainFile, client.OptionTLSCACert: otherCAFile}, ok: false},
		{name: "UntrustedCertificate", dsn: files{client.OptionTLSChain: otherChainFile, client.OptionTLSCACert: caFile}, ok: false},
		{name: "EnvRootsVerify", srv: secure.URL, mode: client.TLSVerify, env: files{client.EnvTLSCACert: caFile}, ok: true},
		{name: "EnvIgnoredWithoutTLS", srv: cleartext.URL, mode: client.TLSDisable, env: files{client.EnvTLSChain: missing, client.EnvTLSCert: certFile}, ok: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setCertEnv(t, tc.env)

			srv, mode := mtls.URL, client.TLSMutual
			if tc.srv != "" {
				srv, mode = tc.srv, tc.mode
			}

			cli, err := client.New(certDSN(srv, mode, tc.dsn), tc.opts...)
			require.NoError(t, err, "expected the client to be created with the certificate files")

			_, err = cli.Status(t.Context())
			if !tc.ok {
				require.Error(t, err, "expected the certificate files not to connect")
				return
			}
			require.NoError(t, err, "expected the certificate files to connect")
		})
	}

	t.Run("Invalid", func(t *testing.T) {
		emptyFile := certstest.WriteFile(t, []byte("not a certificate"))

		tests := []struct {
			name string
			mode client.TLSMode
			dsn  files
			env  files
			opts []client.ClientOption
			err  error
		}{
			{name: "DSNCertWithoutKey", dsn: files{client.OptionTLSCert: certFile}, err: client.ErrCertificateKeyPair},
			{name: "DSNKeyWithoutCert", dsn: files{client.OptionTLSKey: keyFile}, err: client.ErrCertificateKeyPair},
			{name: "DSNChainAndCert", dsn: files{client.OptionTLSChain: chainFile, client.OptionTLSCert: certFile, client.OptionTLSKey: keyFile}, err: client.ErrCertificateConflict},
			{name: "DSNWithoutTLS", mode: client.TLSDisable, dsn: files{client.OptionTLSChain: chainFile}, err: client.ErrTLSDisabled},
			{name: "DSNWithClient", dsn: files{client.OptionTLSChain: chainFile}, opts: []client.ClientOption{client.WithClient(&http.Client{})}, err: client.ErrClientTransport},
			{name: "EnvCertWithoutKey", env: files{client.EnvTLSCert: certFile}, err: client.ErrCertificateKeyPair},
			{name: "EnvChainAndCert", env: files{client.EnvTLSChain: chainFile, client.EnvTLSCert: certFile, client.EnvTLSKey: keyFile}, err: client.ErrCertificateConflict},
			{name: "EmptyCABundle", dsn: files{client.OptionTLSCACert: emptyFile, client.OptionTLSChain: chainFile}, err: client.ErrNoCACertificates},
			{name: "MissingChain", dsn: files{client.OptionTLSChain: missing}},
			{name: "MissingKey", env: files{client.EnvTLSCert: certFile, client.EnvTLSKey: missing}},
			{name: "MissingCABundle", dsn: files{client.OptionTLSCACert: missing, client.OptionTLSChain: chainFile}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				setCertEnv(t, tc.env)

				mode := tc.mode
				if mode == "" {
					mode = client.TLSMutual
				}

				cli, err := client.New(certDSN(mtls.URL, mode, tc.dsn), tc.opts...)
				require.Error(t, err, "expected the client not to be created with invalid certificate files")
				require.Nil(t, cli, "expected no client with an error")
				if tc.err != nil {
					require.ErrorIs(t, err, tc.err, "expected the error of the invalid certificate files")
				}
			})
		}
	})
}

// Sets every certificate environment variable for the test, to its value in env or to
// empty (which is treated as unset), so that the environment of the test runner does
// not leak into the test.
func setCertEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, key := range []string{client.EnvTLSCACert, client.EnvTLSCert, client.EnvTLSKey, client.EnvTLSChain} {
		t.Setenv(key, env[key])
	}
}

// Returns the DSN of the server URL with the TLS mode and the certificate options.
func certDSN(srv string, mode client.TLSMode, options map[string]string) string {
	u, _ := url.Parse(srv)
	query := url.Values{"tlsmode": {string(mode)}}
	for key, value := range options {
		query.Set(key, value)
	}
	return "honu://" + u.Host + "?" + query.Encode()
}
