package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/confire/contest"
	"go.rtnl.ai/confire/env"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/logger"
)

var testEnv = contest.Env{
	"HONU_PID":               "24",
	"HONU_MAINTENANCE":       "true",
	"HONU_LOG_LEVEL":         "debug",
	"HONU_CONSOLE_LOG":       "true",
	"HONU_GOOGLE_LOG":        "true",
	"HONU_BIND_ADDR":         "127.0.0.1:443",
	"HONU_READ_TIMEOUT":      "2m",
	"HONU_WRITE_TIMEOUT":     "4m",
	"HONU_IDLE_TIMEOUT":      "60m",
	"HONU_STORE_READONLY":    "true",
	"HONU_STORE_DATA_PATH":   "/tmp/honu",
	"HONU_STORE_CONCURRENCY": "512",
}

// This config should always pass validation and should match the testEnv.
var validConfig = &config.Config{
	Config: logger.Config{
		LogLevel:   logger.LevelDecoder(logger.LevelDebug),
		ConsoleLog: true,
		GoogleLog:  true,
	},
	PID:          24,
	Maintenance:  true,
	BindAddr:     "127.0.0.1:443",
	ReadTimeout:  2 * time.Minute,
	WriteTimeout: 4 * time.Minute,
	IdleTimeout:  60 * time.Minute,
	Store: config.StoreConfig{
		ReadOnly:    true,
		DataPath:    "/tmp/honu",
		Concurrency: 512,
	},
}

func TestConfig(t *testing.T) {
	// Set required environment variables and cleanup after the test is complete.
	t.Cleanup(testEnv.Set())

	conf, err := config.New()
	require.NoError(t, err, "could not process configuration from the environment")

	// Ensure configuration is correctly set from the environment
	require.Equal(t, validConfig, conf, "valid config should be equal to the expected valid config")
}

func TestDefaults(t *testing.T) {
	// Clear all honu environment variables then set only the required ones.
	t.Cleanup(testEnv.Clear())
	t.Cleanup(testEnv.Set("HONU_PID", "HONU_STORE_DATA_PATH"))

	conf, err := config.New()
	require.NoError(t, err, "expected config to be valid with only the required values set")

	expected := &config.Config{
		Config: logger.Config{
			LogLevel:   logger.LevelDecoder(logger.LevelInfo),
			ConsoleLog: false,
			GoogleLog:  false,
		},
		PID:          24,
		Maintenance:  false,
		BindAddr:     ":3264",
		ReadTimeout:  20 * time.Second,
		WriteTimeout: 20 * time.Second,
		IdleTimeout:  10 * time.Minute,
		Store: config.StoreConfig{
			ReadOnly:    false,
			DataPath:    "/tmp/honu",
			Concurrency: 1024,
		},
	}
	require.Equal(t, expected, conf, "expected unset values to be populated from the defaults")
	require.Equal(t, logger.LevelInfo, conf.GetLogLevel(), "expected the default log level to be info")
}

func TestRequired(t *testing.T) {
	testCases := []struct {
		name    string
		unset   []string
		missing []string
	}{
		{"PID", []string{"HONU_PID"}, []string{"PID"}},
		{"DataPath", []string{"HONU_STORE_DATA_PATH"}, []string{"DataPath"}},
		{"Both", []string{"HONU_PID", "HONU_STORE_DATA_PATH"}, []string{"PID", "DataPath"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(testEnv.Set())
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
		{"HONU_PID", "-1"},
		{"HONU_READ_TIMEOUT", "20"},
		{"HONU_STORE_CONCURRENCY", "many"},
	}

	for _, tc := range testCases {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Cleanup(testEnv.Set())
			t.Cleanup(contest.Env{tc.key: tc.value}.Set())

			conf, err := config.New()
			require.Error(t, err, "expected an error when %s cannot be parsed", tc.key)
			require.ErrorContains(t, err, tc.key, "expected the error to identify the environment variable")
			require.Nil(t, conf, "expected no config to be returned when parsing fails")
		})
	}

	t.Run("UnknownLevel", func(t *testing.T) {
		t.Cleanup(testEnv.Set())
		t.Cleanup(contest.Env{"HONU_LOG_LEVEL": "loud"}.Set())

		_, err := config.New()
		require.ErrorIs(t, err, logger.ErrUnknownLevel, "expected the log level decoder error to be wrapped")
	})
}

func TestEnvironmentVariables(t *testing.T) {
	// The logger config is embedded so that its environment variables use the honu
	// prefix directly; this test guards against changes to the variable names.
	infos, err := env.Gather(config.Prefix, &config.Config{})
	require.NoError(t, err, "expected to be able to gather the environment variables")

	keys := make([]string, 0, len(infos))
	for _, info := range infos {
		keys = append(keys, info.Key)
	}

	expected := make([]string, 0, len(testEnv))
	for key := range testEnv {
		expected = append(expected, key)
	}

	require.ElementsMatch(t, expected, keys, "expected the config to be loaded from exactly the honu environment variables")
}
