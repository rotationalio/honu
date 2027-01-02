package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/confire"
	"go.rtnl.ai/confire/contest"
	"go.rtnl.ai/confire/env"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/x/region"
)

var testEnv = contest.Env{
	"HONU_PID":                      "24",
	"HONU_REGION":                   "gcp-us-east-1b",
	"HONU_MAINTENANCE":              "true",
	"HONU_LOG_LEVEL":                "debug",
	"HONU_CONSOLE_LOG":              "true",
	"HONU_GOOGLE_LOG":               "true",
	"HONU_BIND_ADDR":                "127.0.0.1:443",
	"HONU_NAME":                     "honu-a",
	"HONU_ADVERTISE_ADDR":           "honu-a.example.com,10.0.1.5:8000",
	"HONU_BOOTSTRAP_PEERS":          "/etc/honu/peers.json",
	"HONU_CLUSTER":                  "reef-cluster",
	"HONU_NETWORK":                  "reef-vpc",
	"HONU_READ_TIMEOUT":             "2m",
	"HONU_WRITE_TIMEOUT":            "4m",
	"HONU_IDLE_TIMEOUT":             "60m",
	"HONU_MAX_DOCUMENT_SIZE":        "1048576",
	"HONU_STORE_READONLY":           "true",
	"HONU_DATA_DIR":                 "/tmp/honu",
	"HONU_STORE_INITIAL_MMAP_SIZE":  "1073741824",
	"HONU_BACKUP_TIMEOUT":           "30m",
	"HONU_BACKUP_REJECT_CONCURRENT": "true",
	"HONU_TLS_CHAIN_PATH":           "/etc/honu/chain.pem",
	"HONU_TLS_VERIFY_CLIENTS":       "true",
	"HONU_AUTH_ADMIN_USERNAME":      "admin",
	"HONU_AUTH_ADMIN_PASSWORD":      "correct horse battery",
	"HONU_AUTH_TOKEN_LIFETIME":      "30m",
	"HONU_AUTH_KEY_LEAD_TIME":       "12h",
	"HONU_AUTH_KEY_LIFETIME":        "240h",
}

// This config should always pass validation and should match the testEnv.
var validConfig = &config.Config{
	Config: logger.Config{
		LogLevel:   logger.LevelDecoder(logger.LevelDebug),
		ConsoleLog: true,
		GoogleLog:  true,
	},
	PID:             24,
	Region:          region.GCP_US_EAST_1B,
	Maintenance:     true,
	BindAddr:        "127.0.0.1:443",
	ReadTimeout:     2 * time.Minute,
	WriteTimeout:    4 * time.Minute,
	IdleTimeout:     60 * time.Minute,
	MaxDocumentSize: 1 << 20,
	Name:            "honu-a",
	AdvertiseAddr:   []string{"honu-a.example.com", "10.0.1.5:8000"},
	Cluster:         "reef-cluster",
	Network:         "reef-vpc",
	Store: config.StoreConfig{
		ReadOnly:        true,
		DataDir:         "/tmp/honu",
		InitialMmapSize: 1 << 30,
	},
	Backup: config.BackupConfig{
		Timeout:          30 * time.Minute,
		RejectConcurrent: true,
	},
	Auth: config.AuthConfig{
		AdminUsername: "admin",
		AdminPassword: "correct horse battery",
		TokenLifetime: 30 * time.Minute,
		KeyLeadTime:   12 * time.Hour,
		KeyLifetime:   240 * time.Hour,
	},
	TLS: config.TLSConfig{
		ChainPath:     "/etc/honu/chain.pem",
		VerifyClients: true,
	},
}

func TestConfig(t *testing.T) {
	// Set required environment variables and cleanup after the test is complete.
	chainPath := setTestEnv(t)
	peersPath := writePeers(t, "[]")
	t.Cleanup(contest.Env{"HONU_BOOTSTRAP_PEERS": peersPath}.Set())

	conf, err := config.New()
	require.NoError(t, err, "could not process configuration from the environment")

	// Ensure configuration is correctly set from the environment
	expected := *validConfig
	expected.TLS.ChainPath = chainPath
	expected.BootstrapPeers = peersPath
	require.Equal(t, &expected, conf, "valid config should be equal to the expected valid config")
}

func TestDefaults(t *testing.T) {
	// Clear all honu environment variables then set only the required ones.
	t.Cleanup(testEnv.Clear())
	t.Cleanup(testEnv.Set("HONU_PID", "HONU_REGION", "HONU_DATA_DIR"))

	conf, err := config.New()
	require.NoError(t, err, "expected config to be valid with only the required values set")

	expected := &config.Config{
		Config: logger.Config{
			LogLevel:   logger.LevelDecoder(logger.LevelInfo),
			ConsoleLog: false,
			GoogleLog:  false,
		},
		PID:             24,
		Region:          region.GCP_US_EAST_1B,
		Maintenance:     false,
		BindAddr:        ":3264",
		ReadTimeout:     20 * time.Second,
		WriteTimeout:    20 * time.Second,
		IdleTimeout:     10 * time.Minute,
		MaxDocumentSize: config.DefaultMaxDocumentSize,
		Store: config.StoreConfig{
			ReadOnly: false,
			DataDir:  "/tmp/honu",
		},
		Backup: config.BackupConfig{
			Timeout: config.DefaultBackupTimeout,
		},
		Auth: config.AuthConfig{
			TokenLifetime: config.DefaultTokenLifetime,
			KeyLeadTime:   config.DefaultKeyLeadTime,
			KeyLifetime:   config.DefaultKeyLifetime,
		},
	}
	require.Equal(t, expected, conf, "expected unset values to be populated from the defaults")
	require.False(t, conf.TLS.Enabled(), "expected TLS to be disabled by default")
	require.Equal(t, logger.LevelInfo, conf.GetLogLevel(), "expected the default log level to be info")
}

func TestRequired(t *testing.T) {
	testCases := []struct {
		name    string
		unset   []string
		missing []string
	}{
		{"PID", []string{"HONU_PID"}, []string{"PID"}},
		{"Region", []string{"HONU_REGION"}, []string{"Region"}},
		{"DataDir", []string{"HONU_DATA_DIR"}, []string{"DataDir"}},
		{"All", []string{"HONU_PID", "HONU_REGION", "HONU_DATA_DIR"}, []string{"PID", "Region", "DataDir"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setTestEnv(t)
			t.Cleanup(testEnv.Clear(tc.unset...))

			conf, err := config.New()
			require.Error(t, err, "expected an error when required configuration is missing")
			require.Nil(t, conf, "expected no config to be returned when validation fails")
			for _, field := range tc.missing {
				require.ErrorContains(t, err, field+" is required but not set", "expected the error to identify the missing field")
			}
		})
	}
}

func TestInvalid(t *testing.T) {
	testCases := []struct {
		key   string
		value string
	}{
		{"HONU_LOG_LEVEL", "loud"},
		{"HONU_LOG_LEVEL", ""},
		{"HONU_CONSOLE_LOG", "notabool"},
		{"HONU_GOOGLE_LOG", "notabool"},
		{"HONU_TLS_VERIFY_CLIENTS", "notabool"},
		{"HONU_PID", "-1"},
		{"HONU_READ_TIMEOUT", "20"},
		{"HONU_MAX_DOCUMENT_SIZE", "16MiB"},
		{"HONU_REGION", "mars"},
		{"HONU_REGION", "9999999"},
		{"HONU_AUTH_TOKEN_LIFETIME", "forever"},
		{"HONU_AUTH_KEY_LEAD_TIME", "1d"},
		{"HONU_AUTH_KEY_LIFETIME", "forever"},
	}

	for _, tc := range testCases {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			setTestEnv(t)
			t.Cleanup(contest.Env{tc.key: tc.value}.Set())

			conf, err := config.New()
			require.Error(t, err, "expected an error when %s cannot be parsed", tc.key)
			require.ErrorContains(t, err, tc.key, "expected the error to identify the environment variable")
			require.Nil(t, conf, "expected no config to be returned when parsing fails")
		})
	}

	t.Run("UnknownLevel", func(t *testing.T) {
		setTestEnv(t)
		t.Cleanup(contest.Env{"HONU_LOG_LEVEL": "loud"}.Set())

		_, err := config.New()
		require.ErrorIs(t, err, logger.ErrUnknownLevel, "expected the log level decoder error to be wrapped")
	})
}

func TestDocumentSizeLimit(t *testing.T) {
	tests := []struct {
		name     string
		maxSize  int64
		expected int64
	}{
		{"Unset", 0, config.DefaultMaxDocumentSize},
		{"Set", 1 << 10, 1 << 10},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			conf := config.Config{MaxDocumentSize: tc.maxSize}
			require.Equal(t, tc.expected, conf.DocumentSizeLimit(), "expected an unset document size to use the default limit")
		})
	}
}

func TestValidate(t *testing.T) {
	// Validate is tested on configs constructed directly, since the store validates
	// configs that were not loaded from the environment. Validate loads the certificate
	// chain, so the configs use a chain file created for the test.
	chainPath := certstest.NewCA(t, 0).Issue(t).WriteFile(t)
	testCases := []struct {
		name    string
		pid     uint32
		region  region.Region
		maxSize int64
		fields  []string
	}{
		{"Valid", 24, region.GCP_US_EAST_1B, 1 << 20, nil},
		{"DefaultDocumentSize", 24, region.GCP_US_EAST_1B, 0, nil},
		{"ZeroPID", 0, region.GCP_US_EAST_1B, 1 << 20, []string{"pid"}},
		{"UnknownRegion", 24, region.UNKNOWN, 1 << 20, []string{"region"}},
		{"NegativeDocumentSize", 24, region.GCP_US_EAST_1B, -1, []string{"maxDocumentSize"}},
		{"All", 0, region.UNKNOWN, -1, []string{"pid", "region", "maxDocumentSize"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			conf := *validConfig
			conf.TLS.ChainPath = chainPath
			conf.PID = tc.pid
			conf.Region = tc.region
			conf.MaxDocumentSize = tc.maxSize

			err := conf.Validate()
			if len(tc.fields) == 0 {
				require.NoError(t, err, "expected a config with a nonzero PID, a known region, and a document size that is not negative to be valid")
				return
			}

			require.ElementsMatch(t, tc.fields, invalidFields(t, err), "expected every problem to be reported against its field")
		})
	}

	t.Run("Environment", func(t *testing.T) {
		// A zero PID or an UNKNOWN region set in the environment fails both the
		// required check and Validate; the Validate error must be in the result.
		envCases := []struct {
			key   string
			value string
			issue string
		}{
			{"HONU_PID", "0", "pid must not be 0"},
			{"HONU_REGION", "unknown", "region must be a known region other than UNKNOWN"},
			{"HONU_REGION", "0", "region must be a known region other than UNKNOWN"},
		}

		for _, tc := range envCases {
			t.Run(tc.key+"="+tc.value, func(t *testing.T) {
				setTestEnv(t)
				t.Cleanup(contest.Env{tc.key: tc.value}.Set())

				conf, err := config.New()
				require.ErrorContains(t, err, tc.issue, "expected config.New to report the Validate error for %s=%s", tc.key, tc.value)
				require.Nil(t, conf, "expected no config to be returned when validation fails")
			})
		}
	})
}

// Sets the test environment and cleans it up after the test. HONU_TLS_CHAIN_PATH and
// HONU_BOOTSTRAP_PEERS are set to files created for the test, because both are loaded
// when the configuration is validated. Returns the path of the chain file.
func setTestEnv(t *testing.T) string {
	t.Helper()
	path := certstest.NewCA(t, 0).Issue(t).WriteFile(t)
	t.Cleanup(testEnv.Set())
	t.Cleanup(contest.Env{"HONU_TLS_CHAIN_PATH": path}.Set())
	t.Cleanup(contest.Env{"HONU_BOOTSTRAP_PEERS": writePeers(t, "[]")}.Set())
	return path
}

// Returns the fields named by a confire validation error, which is a single
// InvalidConfig when there is one problem and ValidationErrors when there are more.
func invalidFields(t *testing.T, err error) (fields []string) {
	t.Helper()
	if verrs, ok := confire.ValidationErrors(err); ok {
		for _, verr := range verrs {
			fields = append(fields, verr.Field())
		}
		return fields
	}

	cerr, ok := confire.InvalidConfig(err)
	require.True(t, ok, "expected a confire validation error, got %T: %v", err, err)
	return []string{cerr.Field()}
}

func TestEnvironmentVariables(t *testing.T) {
	// The logger config is embedded so that its environment variables use the honu
	// prefix directly; this test guards against changes to the variable names.
	infos, err := env.Gather(config.Prefix, &config.Config{})
	require.NoError(t, err, "expected to be able to gather the environment variables")

	// A field whose env tag names a honu variable, such as HONU_DATA_DIR for the data
	// directory, is set by that variable; confire also reads its prefixed key
	// (HONU_STORE_HONU_DATA_DIR), but the tag is the documented name. Other env tags,
	// such as LOG_LEVEL on the logger config, are unprefixed fallbacks of the key.
	keys := make([]string, 0, len(infos))
	for _, info := range infos {
		if strings.HasPrefix(info.Alt, "HONU_") {
			keys = append(keys, info.Alt)
			continue
		}
		keys = append(keys, info.Key)
	}

	expected := make([]string, 0, len(testEnv))
	for key := range testEnv {
		expected = append(expected, key)
	}

	require.ElementsMatch(t, expected, keys, "expected the config to be loaded from exactly the honu environment variables")
}
