package logger_test

import (
	"encoding/json"
	"log/slog"
	"testing"

	"go.rtnl.ai/honu/pkg/logger"

	"github.com/stretchr/testify/require"
)

func TestLevelDecoder(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		testCases := []struct {
			value    string
			expected slog.Level
		}{
			{"panic", logger.LevelPanic},
			{"FATAL", logger.LevelFatal},
			{"Error", logger.LevelError},
			{"   warn   ", logger.LevelWarn},
			{"iNFo", logger.LevelInfo},
			{"debug", logger.LevelDebug},
			{"trace", logger.LevelTrace},
			{"\tdebug\n", logger.LevelDebug},
		}

		for _, tc := range testCases {
			t.Run(tc.value, func(t *testing.T) {
				var level logger.LevelDecoder
				require.NoError(t, level.Decode(tc.value), "expected %q to be a valid log level", tc.value)
				require.Equal(t, tc.expected, level.Level(), "expected %q to decode to the correct level", tc.value)
			})
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		testCases := []struct {
			value string
			err   string
		}{
			{"notalevel", `unknown log level "notalevel"`},
			{"", `unknown log level ""`},
			{"   ", `unknown log level ""`},
			{"warning", `unknown log level "warning"`},
			{"4", `unknown log level "4"`},
			{"info debug", `unknown log level "info debug"`},
		}

		for _, tc := range testCases {
			t.Run(tc.value, func(t *testing.T) {
				level := logger.LevelDecoder(logger.LevelWarn)
				err := level.Decode(tc.value)
				require.ErrorIs(t, err, logger.ErrUnknownLevel, "expected an unknown level error for %q", tc.value)
				require.EqualError(t, err, tc.err, "expected the error message to include the invalid value")
				require.Equal(t, logger.LevelWarn, level.Level(), "expected the level to be unmodified when decoding fails")
			})
		}
	})
}

func TestLevelDecoderZeroValue(t *testing.T) {
	var level logger.LevelDecoder
	require.Equal(t, logger.LevelInfo, level.Level(), "expected the zero value of the decoder to be the info level")
	require.Equal(t, "info", level.String(), "expected the zero value of the decoder to encode as info")
}

func TestLevelEncoding(t *testing.T) {
	testCases := []struct {
		level    slog.Level
		expected string
	}{
		{logger.LevelPanic, "panic"},
		{logger.LevelFatal, "fatal"},
		{logger.LevelError, "error"},
		{logger.LevelWarn, "warn"},
		{logger.LevelInfo, "info"},
		{logger.LevelDebug, "debug"},
		{logger.LevelTrace, "trace"},
	}

	for _, tc := range testCases {
		t.Run(tc.expected, func(t *testing.T) {
			level := logger.LevelDecoder(tc.level)

			encoded, err := level.Encode()
			require.NoError(t, err, "expected a known level to be encoded")
			require.Equal(t, tc.expected, encoded, "expected the level to be encoded as its name")
			require.Equal(t, tc.expected, level.String(), "expected String to match the encoded name")

			// Ensure the level can be round-tripped through the decoder.
			var decoded logger.LevelDecoder
			require.NoError(t, decoded.Decode(encoded), "expected the encoded level to be decodable")
			require.Equal(t, level, decoded, "expected the level to round trip through encode and decode")
		})
	}

	t.Run("Unknown", func(t *testing.T) {
		// Intermediate levels are valid slog levels but have no configuration name.
		for _, lvl := range []slog.Level{-6, -1, 2, 6, 10, 14, 100} {
			level := logger.LevelDecoder(lvl)
			encoded, err := level.Encode()
			require.ErrorIs(t, err, logger.ErrUnknownLevel, "expected an error encoding intermediate level %d", lvl)
			require.Empty(t, encoded, "expected no name for intermediate level %d", lvl)
			require.Empty(t, level.String(), "expected String to be empty for intermediate level %d", lvl)
		}
	})
}

func TestUnmarshaler(t *testing.T) {
	type Config struct {
		Level logger.LevelDecoder `json:"level"`
	}

	t.Run("Valid", func(t *testing.T) {
		var conf Config
		require.NoError(t, json.Unmarshal([]byte(`{"level": "PANIC"}`), &conf), "could not unmarshal level decoder in json file")
		require.Equal(t, logger.LevelPanic, conf.Level.Level(), "expected panic level to be unmarshaled from json")
	})

	t.Run("UnknownLevel", func(t *testing.T) {
		var conf Config
		err := json.Unmarshal([]byte(`{"level": "loud"}`), &conf)
		require.ErrorIs(t, err, logger.ErrUnknownLevel, "expected an unknown level error from json")
	})

	t.Run("NotAString", func(t *testing.T) {
		var conf Config
		err := json.Unmarshal([]byte(`{"level": 4}`), &conf)
		require.Error(t, err, "expected an error when the level is not a json string")
		require.NotErrorIs(t, err, logger.ErrUnknownLevel, "expected a json type error rather than an unknown level error")
	})
}

func TestMarshaler(t *testing.T) {
	type Config struct {
		Level logger.LevelDecoder `json:"level"`
	}

	testCases := []struct {
		level    slog.Level
		expected string
	}{
		{logger.LevelPanic, `{"level":"panic"}`},
		{logger.LevelFatal, `{"level":"fatal"}`},
		{logger.LevelError, `{"level":"error"}`},
		{logger.LevelWarn, `{"level":"warn"}`},
		{logger.LevelInfo, `{"level":"info"}`},
		{logger.LevelDebug, `{"level":"debug"}`},
		{logger.LevelTrace, `{"level":"trace"}`},
	}

	for _, tc := range testCases {
		t.Run(tc.expected, func(t *testing.T) {
			data, err := json.Marshal(Config{Level: logger.LevelDecoder(tc.level)})
			require.NoError(t, err, "could not marshal data into json")
			require.JSONEq(t, tc.expected, string(data), "expected level to be marshaled as its name")

			var conf Config
			require.NoError(t, json.Unmarshal(data, &conf), "expected marshaled level to be unmarshaled")
			require.Equal(t, tc.level, conf.Level.Level(), "expected the level to round trip through json")
		})
	}

	t.Run("Unknown", func(t *testing.T) {
		_, err := json.Marshal(Config{Level: logger.LevelDecoder(2)})
		require.ErrorIs(t, err, logger.ErrUnknownLevel, "expected an error marshaling an intermediate level")
	})
}
