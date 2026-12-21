package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/config"
)

func TestValidateAuth(t *testing.T) {
	chainPath := certstest.NewCA(t, 0).Issue(t).WriteFile(t)
	testCases := []struct {
		name     string
		username string
		password string
		lifetime time.Duration
		lead     time.Duration
		fields   []string
	}{
		{"NoAdmin", "", "", time.Hour, 24 * time.Hour, nil},
		{"Admin", "admin", "secret", time.Hour, 24 * time.Hour, nil},
		{"ZeroDurationsUseDefaults", "", "", 0, 0, nil},
		{"UsernameOnly", "admin", "", time.Hour, 24 * time.Hour, []string{"auth.adminPassword"}},
		{"PasswordOnly", "", "secret", time.Hour, 24 * time.Hour, []string{"auth.adminUsername"}},
		{"NegativeTokenLifetime", "", "", -time.Second, 24 * time.Hour, []string{"auth.tokenLifetime"}},
		{"NegativeKeyLeadTime", "", "", time.Hour, -time.Second, []string{"auth.keyLeadTime"}},
		{"All", "admin", "", -1, -1, []string{"auth.adminPassword", "auth.tokenLifetime", "auth.keyLeadTime"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			conf := *validConfig
			conf.TLS.ChainPath = chainPath
			conf.Auth = config.AuthConfig{
				AdminUsername: tc.username,
				AdminPassword: tc.password,
				TokenLifetime: tc.lifetime,
				KeyLeadTime:   tc.lead,
			}

			err := conf.Validate()
			if len(tc.fields) == 0 {
				require.NoError(t, err, "expected a config with a complete admin user and positive lifetimes to be valid")
				return
			}

			require.ElementsMatch(t, tc.fields, invalidFields(t, err), "expected every authentication problem to be reported against its field")
		})
	}
}

func TestAuthDefaults(t *testing.T) {
	tests := []struct {
		name     string
		config   config.AuthConfig
		lifetime time.Duration
		lead     time.Duration
	}{
		{"Unset", config.AuthConfig{}, config.DefaultTokenLifetime, config.DefaultKeyLeadTime},
		{"Set", config.AuthConfig{TokenLifetime: time.Minute, KeyLeadTime: time.Hour}, time.Minute, time.Hour},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.lifetime, tc.config.GetTokenLifetime(), "expected an unset token lifetime to use the default")
			require.Equal(t, tc.lead, tc.config.GetKeyLeadTime(), "expected an unset key lead time to use the default")
		})
	}
}
