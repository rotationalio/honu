package config_test

import (
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/confire/contest"
	"go.rtnl.ai/honu/pkg/certs"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/config"
)

func TestTLSValidate(t *testing.T) {
	ca := certstest.NewCA(t, 1)
	valid := ca.Issue(t).WriteFile(t)

	testCases := []struct {
		name   string
		conf   config.TLSConfig
		field  string
		target error
	}{
		{
			name: "Disabled",
			conf: config.TLSConfig{},
		},
		{
			name: "Enabled",
			conf: config.TLSConfig{ChainPath: valid},
		},
		{
			name: "VerifyClients",
			conf: config.TLSConfig{ChainPath: valid, VerifyClients: true},
		},
		{
			name:  "VerifyClientsWithoutChain",
			conf:  config.TLSConfig{VerifyClients: true},
			field: "tls.verifyClients",
		},
		{
			name:   "Missing",
			conf:   config.TLSConfig{ChainPath: filepath.Join(t.TempDir(), "missing.pem")},
			field:  "tls.chainPath",
			target: fs.ErrNotExist,
		},
		{
			name:  "Directory",
			conf:  config.TLSConfig{ChainPath: t.TempDir()},
			field: "tls.chainPath",
		},
		{
			name:   "NotAChain",
			conf:   config.TLSConfig{ChainPath: certstest.WriteFile(t, []byte("not a certificate chain\n"))},
			field:  "tls.chainPath",
			target: certs.ErrNoCertificates,
		},
		{
			name:   "Expired",
			conf:   config.TLSConfig{ChainPath: ca.Issue(t, certstest.Expired()).WriteFile(t)},
			field:  "tls.chainPath",
			target: certs.ErrExpired,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.conf.Validate()
			if tc.field == "" {
				require.NoError(t, err, "expected the TLS configuration to be valid")
				return
			}

			require.Equal(t, []string{tc.field}, invalidFields(t, err), "expected the problem to be reported against its field")
			if tc.target != nil {
				require.ErrorIs(t, err, tc.target, "expected the underlying error to be wrapped so callers can check for it")
			}
		})
	}
}

// An invalid chain file must stop config.New, so that the server never starts its
// subsystems, and must be reported exactly once.
func TestTLSFromEnvironment(t *testing.T) {
	ca := certstest.NewCA(t, 0)

	testCases := []struct {
		name   string
		env    contest.Env
		field  string
		target error
	}{
		{
			name: "Valid",
			env:  contest.Env{"HONU_TLS_CHAIN_PATH": ca.Issue(t).WriteFile(t)},
		},
		{
			name:   "Missing",
			env:    contest.Env{"HONU_TLS_CHAIN_PATH": filepath.Join(t.TempDir(), "missing.pem")},
			field:  "tls.chainPath",
			target: fs.ErrNotExist,
		},
		{
			name:   "Expired",
			env:    contest.Env{"HONU_TLS_CHAIN_PATH": ca.Issue(t, certstest.Expired()).WriteFile(t)},
			field:  "tls.chainPath",
			target: certs.ErrExpired,
		},
		{
			name:  "VerifyClientsWithoutChain",
			env:   contest.Env{"HONU_TLS_CHAIN_PATH": "", "HONU_TLS_VERIFY_CLIENTS": "true"},
			field: "tls.verifyClients",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setTestEnv(t)
			t.Cleanup(tc.env.Set())

			conf, err := config.New()
			if tc.field == "" {
				require.NoError(t, err, "expected a valid certificate chain to load")
				require.True(t, conf.TLS.Enabled(), "expected TLS to be enabled with a chain path")
				return
			}

			require.Nil(t, conf, "expected no config when the TLS configuration is invalid")
			require.Equal(t, []string{tc.field}, invalidFields(t, err), "expected confire to report the TLS problem exactly once")
			if tc.target != nil {
				require.ErrorIs(t, err, tc.target, "expected the underlying error to be wrapped so callers can check for it")
			}
		})
	}
}
