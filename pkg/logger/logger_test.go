package logger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/logger"
)

var (
	errBadThings = errors.New("bad things")
	errRunAway   = errors.New("run away")
)

// testConfig returns a logger config for testing.
func testConfig(level slog.Level, console, google bool) logger.Config {
	return logger.Config{LogLevel: logger.LevelDecoder(level), ConsoleLog: console, GoogleLog: google}
}

// TestInit must run before any test that modifies the global logger; tests that do
// modify the global logger must restore it with restoreGlobal.
func TestInit(t *testing.T) {
	require.Equal(t, logger.LevelInfo, logger.Level(), "expected the global logger to default to the info level")
	require.IsType(t, &slog.JSONHandler{}, slog.Default().Handler(), "expected the global logger to default to json")
	require.True(t, slog.Default().Enabled(context.Background(), logger.LevelInfo), "expected info logs to be enabled by default")
	require.False(t, slog.Default().Enabled(context.Background(), logger.LevelDebug), "expected debug logs to be disabled by default")
}

func TestGoogleLogging(t *testing.T) {
	buf := &bytes.Buffer{}
	log := logger.New(buf, testConfig(logger.LevelTrace, false, true))

	testCases := []struct {
		level    slog.Level
		severity string
	}{
		{logger.LevelTrace, logger.GCPDebugLevel},
		{logger.LevelDebug, logger.GCPDebugLevel},
		{logger.LevelInfo, logger.GCPInfoLevel},
		{logger.LevelWarn, logger.GCPWarningLevel},
		{logger.LevelError, logger.GCPErrorLevel},
		{logger.LevelFatal, logger.GCPCriticalLevel},
		{logger.LevelPanic, logger.GCPAlertLevel},
	}

	for _, tc := range testCases {
		t.Run(tc.severity+"/"+logger.LevelName(tc.level), func(t *testing.T) {
			buf.Reset()
			log.LogAttrs(context.Background(), tc.level, "hello world", slog.String("extra", "foo"), logger.Err(errBadThings))

			rec := parseJSON(t, buf)
			require.Equal(t, tc.severity, rec[logger.GCPFieldKeySeverity], "expected level to be mapped to the GCP severity")
			require.Equal(t, "hello world", rec[logger.GCPFieldKeyMsg], "expected message to use the GCP message key")
			require.NotEmpty(t, rec[logger.GCPFieldKeyTime], "expected timestamp to use the GCP time key")
			require.NotContains(t, rec, slog.LevelKey, "expected level key to be replaced by severity")
			require.NotContains(t, rec, slog.MessageKey, "expected msg key to be replaced by message")
			require.Equal(t, pkg.ServiceName, rec[logger.ServiceKey], "expected service name on every record")
			require.Equal(t, pkg.Version(false), rec[logger.VersionKey], "expected version on every record")
			require.Equal(t, "foo", rec["extra"], "expected additional attributes to be logged")
			require.Equal(t, errBadThings.Error(), rec[logger.ErrorKey], "expected error to be logged with the error key")
		})
	}
}

func TestJSONLogging(t *testing.T) {
	buf := &bytes.Buffer{}
	log := logger.New(buf, testConfig(logger.LevelTrace, false, false))

	testCases := []struct {
		level slog.Level
		name  string
	}{
		{logger.LevelTrace, logger.TraceLevelName},
		{logger.LevelDebug, logger.DebugLevelName},
		{logger.LevelInfo, logger.InfoLevelName},
		{logger.LevelWarn, logger.WarnLevelName},
		{logger.LevelError, logger.ErrorLevelName},
		{logger.LevelFatal, logger.FatalLevelName},
		{logger.LevelPanic, logger.PanicLevelName},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			log.LogAttrs(context.Background(), tc.level, "hello world")

			rec := parseJSON(t, buf)
			require.Equal(t, tc.name, rec[slog.LevelKey], "expected level to be rendered with the honu level name")
			require.Equal(t, "hello world", rec[slog.MessageKey], "expected message to use the default slog key")
			require.NotEmpty(t, rec[slog.TimeKey], "expected a timestamp on every record")
			require.NotContains(t, rec, logger.GCPFieldKeySeverity, "expected no GCP severity when google logging is disabled")
			require.Equal(t, pkg.ServiceName, rec[logger.ServiceKey], "expected service name on every record")
			require.Equal(t, pkg.Version(false), rec[logger.VersionKey], "expected version on every record")
		})
	}
}

func TestConsoleLogging(t *testing.T) {
	buf := &bytes.Buffer{}
	log := logger.New(buf, testConfig(logger.LevelInfo, true, false))

	log.Warn("don't run with scissors", slog.String("extra", "foo"))
	out := buf.String()

	require.False(t, json.Valid(buf.Bytes()), "expected console output to not be json")
	require.Contains(t, out, "level=WARN", "expected human readable level")
	require.Contains(t, out, `msg="don't run with scissors"`, "expected human readable message")
	require.Contains(t, out, "service="+pkg.ServiceName, "expected service name on every record")
	require.Contains(t, out, "extra=foo", "expected additional attributes to be logged")
}

func TestLevelFiltering(t *testing.T) {
	buf := &bytes.Buffer{}
	log := logger.New(buf, testConfig(logger.LevelWarn, false, false))

	log.Info("should not be logged")
	require.Zero(t, buf.Len(), "expected info logs to be filtered at the warn level")

	log.LogAttrs(context.Background(), logger.LevelTrace, "should not be logged")
	require.Zero(t, buf.Len(), "expected trace logs to be filtered at the warn level")

	log.Warn("should be logged")
	require.NotZero(t, buf.Len(), "expected warn logs to be written at the warn level")
}

func TestConfigure(t *testing.T) {
	testCases := []struct {
		name    string
		conf    logger.Config
		level   slog.Level
		handler slog.Handler
	}{
		{"Zero", logger.Config{}, logger.LevelInfo, &slog.JSONHandler{}},
		{"JSON", testConfig(logger.LevelError, false, false), logger.LevelError, &slog.JSONHandler{}},
		{"Google", testConfig(logger.LevelTrace, false, true), logger.LevelTrace, &slog.JSONHandler{}},
		{"Console", testConfig(logger.LevelDebug, true, false), logger.LevelDebug, &slog.TextHandler{}},
		{"GoogleConsole", testConfig(logger.LevelWarn, true, true), logger.LevelWarn, &slog.TextHandler{}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			restoreGlobal(t)
			logger.Configure(tc.conf)

			require.Equal(t, tc.level, logger.Level(), "expected configure to set the global level")
			require.IsType(t, tc.handler, slog.Default().Handler(), "expected configure to set the handler type")
			require.Same(t, slog.Default(), logger.Default(), "expected the global logger to be the slog default")
			require.True(t, slog.Default().Enabled(context.Background(), tc.level), "expected the configured level to be enabled")
			require.False(t, slog.Default().Enabled(context.Background(), tc.level-1), "expected levels below the configured level to be disabled")
		})
	}
}

func TestSetLevel(t *testing.T) {
	restoreGlobal(t)
	logger.Configure(testConfig(logger.LevelError, false, false))

	// The global logger must respond to level changes without being reconfigured.
	log := slog.Default()
	require.False(t, log.Enabled(context.Background(), logger.LevelDebug), "expected debug to be disabled at the error level")

	logger.SetLevel(logger.LevelDebug)
	require.Equal(t, logger.LevelDebug, logger.Level(), "expected set level to modify the global level")
	require.True(t, log.Enabled(context.Background(), logger.LevelDebug), "expected the existing logger to observe the new level")
}

func TestHelpers(t *testing.T) {
	restoreGlobal(t)
	buf := &bytes.Buffer{}
	slog.SetDefault(logger.New(buf, testConfig(logger.LevelTrace, false, true)))

	testCases := []struct {
		name     string
		log      func(string, ...slog.Attr)
		severity string
	}{
		{"Trace", logger.Trace, logger.GCPDebugLevel},
		{"Debug", logger.Debug, logger.GCPDebugLevel},
		{"Info", logger.Info, logger.GCPInfoLevel},
		{"Warn", logger.Warn, logger.GCPWarningLevel},
		{"Error", logger.Error, logger.GCPErrorLevel},
		{"Log", func(msg string, attrs ...slog.Attr) {
			logger.Log(context.Background(), logger.LevelFatal, msg, attrs...)
		}, logger.GCPCriticalLevel},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.log("helper message", slog.Int("count", 42), logger.Err(errBadThings))
			rec := parseJSON(t, buf)
			require.Equal(t, tc.severity, rec[logger.GCPFieldKeySeverity], "expected the helper to log at the correct severity")
			require.Equal(t, "helper message", rec[logger.GCPFieldKeyMsg], "expected the helper to log the message")
			require.Equal(t, float64(42), rec["count"], "expected the helper to log the attributes")
			require.Equal(t, errBadThings.Error(), rec[logger.ErrorKey], "expected the error attribute to be logged")
			require.Equal(t, pkg.ServiceName, rec[logger.ServiceKey], "expected the helper to use the global logger")
		})
	}

	t.Run("Filtered", func(t *testing.T) {
		slog.SetDefault(logger.New(buf, testConfig(logger.LevelError, false, true)))
		logger.Trace("filtered")
		logger.Debug("filtered")
		logger.Info("filtered")
		logger.Warn("filtered")
		require.Zero(t, buf.Len(), "expected helpers below the global level to be filtered")
	})

	t.Run("Panic", func(t *testing.T) {
		require.PanicsWithValue(t, "squeeeee!!!", func() {
			logger.Panic("squeeeee!!!", logger.Err(errRunAway))
		}, "expected panic helper to panic with the message")

		rec := parseJSON(t, buf)
		require.Equal(t, logger.GCPAlertLevel, rec[logger.GCPFieldKeySeverity], "expected panic helper to log at alert severity")
		require.Equal(t, "squeeeee!!!", rec[logger.GCPFieldKeyMsg], "expected panic message to be logged before panicking")
		require.Equal(t, errRunAway.Error(), rec[logger.ErrorKey], "expected panic attributes to be logged")
	})
}

// Fatal exits the process so it is tested by running this test in a subprocess.
func TestFatal(t *testing.T) {
	if os.Getenv(fatalEnv) == "1" {
		slog.SetDefault(logger.New(os.Stdout, testConfig(logger.LevelInfo, false, true)))
		logger.Fatal("dying", logger.Err(errBadThings))
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestFatal$")
	cmd.Env = append(os.Environ(), fatalEnv+"=1")
	out, err := cmd.Output()

	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr, "expected the fatal helper to exit the process with an error")
	require.Equal(t, 1, exitErr.ExitCode(), "expected the fatal helper to exit with status code 1")

	rec := parseJSON(t, bytes.NewBuffer(out))
	require.Equal(t, logger.GCPCriticalLevel, rec[logger.GCPFieldKeySeverity], "expected fatal to log at critical severity")
	require.Equal(t, "dying", rec[logger.GCPFieldKeyMsg], "expected the fatal message to be logged before exiting")
	require.Equal(t, errBadThings.Error(), rec[logger.ErrorKey], "expected fatal attributes to be logged before exiting")
}

func TestLevelNames(t *testing.T) {
	// Intermediate levels are mapped to the closest named level below them.
	testCases := []struct {
		level    slog.Level
		name     string
		severity string
	}{
		{-100, logger.TraceLevelName, logger.GCPDebugLevel},
		{logger.LevelTrace, logger.TraceLevelName, logger.GCPDebugLevel},
		{-5, logger.TraceLevelName, logger.GCPDebugLevel},
		{logger.LevelDebug, logger.DebugLevelName, logger.GCPDebugLevel},
		{-1, logger.DebugLevelName, logger.GCPDebugLevel},
		{logger.LevelInfo, logger.InfoLevelName, logger.GCPInfoLevel},
		{3, logger.InfoLevelName, logger.GCPInfoLevel},
		{logger.LevelWarn, logger.WarnLevelName, logger.GCPWarningLevel},
		{7, logger.WarnLevelName, logger.GCPWarningLevel},
		{logger.LevelError, logger.ErrorLevelName, logger.GCPErrorLevel},
		{11, logger.ErrorLevelName, logger.GCPErrorLevel},
		{logger.LevelFatal, logger.FatalLevelName, logger.GCPCriticalLevel},
		{15, logger.FatalLevelName, logger.GCPCriticalLevel},
		{logger.LevelPanic, logger.PanicLevelName, logger.GCPAlertLevel},
		{100, logger.PanicLevelName, logger.GCPAlertLevel},
	}

	for _, tc := range testCases {
		t.Run(tc.level.String(), func(t *testing.T) {
			require.Equal(t, tc.name, logger.LevelName(tc.level), "expected the level to map to the correct name")
			require.Equal(t, tc.severity, logger.GCPSeverity(tc.level), "expected the level to map to the correct GCP severity")
		})
	}
}

func TestAttributeRewriting(t *testing.T) {
	t.Run("Google", func(t *testing.T) {
		buf := &bytes.Buffer{}
		log := logger.New(buf, testConfig(logger.LevelInfo, false, true))

		// Attributes in groups must not be renamed or have their values rewritten.
		log.Info("grouped", slog.Group("request", slog.String("msg", "inner"), slog.Any("level", logger.LevelWarn)))
		rec := parseJSON(t, buf)
		require.Equal(t, logger.GCPInfoLevel, rec[logger.GCPFieldKeySeverity], "expected the record severity to be set")
		group, ok := rec["request"].(map[string]any)
		require.True(t, ok, "expected the group to be logged as a json object")
		require.Equal(t, "inner", group[slog.MessageKey], "expected grouped msg keys to not be renamed")
		require.Equal(t, "WARN", group[slog.LevelKey], "expected grouped levels to not be mapped to a severity")
		require.NotContains(t, group, logger.GCPFieldKeySeverity, "expected no severity key in the group")

		// Attributes on a logger created with WithGroup must not be rewritten either.
		log.WithGroup("sub").Info("with group", slog.String("msg", "inner"))
		rec = parseJSON(t, buf)
		require.Equal(t, "with group", rec[logger.GCPFieldKeyMsg], "expected the record message to be renamed")
		require.Equal(t, map[string]any{slog.MessageKey: "inner"}, rec["sub"], "expected grouped attributes to not be renamed")

		// Top-level user attributes keyed "level" that are not slog levels are unchanged.
		for _, attr := range []slog.Attr{slog.String("level", "user"), slog.Any("level", []string{"user"})} {
			log.Info("user level", attr)
			out := buf.String()
			rec = parseJSON(t, bytes.NewBufferString(out))
			require.Equal(t, logger.GCPInfoLevel, rec[logger.GCPFieldKeySeverity], "expected the record severity to be set")
			require.Contains(t, out, `"level":`, "expected the user level attribute to be logged with its key unchanged")
			require.Equal(t, 1, strings.Count(out, `"severity":`), "expected the user level attribute to not be mapped to a severity")
			buf.Reset()
		}
	})

	t.Run("JSONUserLevel", func(t *testing.T) {
		buf := &bytes.Buffer{}
		log := logger.New(buf, testConfig(logger.LevelInfo, false, false))

		// A string attribute keyed "level" is passed through without modification.
		log.Info("user level", slog.String("color", "blue"), slog.Int("level", 7))
		out := buf.String()
		require.Contains(t, out, `"level":"INFO"`, "expected the record level to be named")
		require.Contains(t, out, `"level":7`, "expected the user level attribute to be unchanged")
	})

	t.Run("JSON", func(t *testing.T) {
		buf := &bytes.Buffer{}
		log := logger.New(buf, testConfig(logger.LevelInfo, false, false))

		log.Info("grouped", slog.Group("request", slog.Any("level", logger.LevelFatal)))
		rec := parseJSON(t, buf)
		require.Equal(t, logger.InfoLevelName, rec[slog.LevelKey], "expected the record level to be named")
		require.Equal(t, map[string]any{slog.LevelKey: "ERROR+4"}, rec["request"], "expected grouped levels to not be renamed")
	})

	t.Run("Console", func(t *testing.T) {
		buf := &bytes.Buffer{}
		log := logger.New(buf, testConfig(logger.LevelTrace, true, true))

		log.LogAttrs(context.Background(), logger.LevelFatal, "console google")
		out := buf.String()
		require.Contains(t, out, "severity="+logger.GCPCriticalLevel, "expected google severities in console output when enabled")
		require.Contains(t, out, `message="console google"`, "expected google message key in console output when enabled")
		require.NotContains(t, out, "level=", "expected no level key in console output when google is enabled")
	})
}

func TestAllocations(t *testing.T) {
	if raceEnabled {
		t.Skip("allocations are not accurately measured with the race detector enabled")
	}

	formats := []struct {
		name string
		conf logger.Config
	}{
		{"json", testConfig(logger.LevelTrace, false, false)},
		{"google", testConfig(logger.LevelTrace, false, true)},
		{"console", testConfig(logger.LevelTrace, true, false)},
	}

	// When ReplaceAttr is set, slog boxes the record level into an any before calling
	// it; Go only avoids allocating for small non-negative integers, so the negative
	// debug and trace levels incur a single 8 byte allocation inside of slog. This only
	// happens when those levels are enabled; filtered records never reach the handler.
	levels := []struct {
		level  slog.Level
		allocs float64
	}{
		{logger.LevelTrace, 1},
		{logger.LevelDebug, 1},
		{logger.LevelInfo, 0},
		{logger.LevelWarn, 0},
		{logger.LevelError, 0},
		{logger.LevelFatal, 0},
		{logger.LevelPanic, 0},
	}

	for _, format := range formats {
		log := logger.New(io.Discard, format.conf)
		for _, tc := range levels {
			t.Run(format.name+"/"+logger.LevelName(tc.level), func(t *testing.T) {
				allocs := testing.AllocsPerRun(100, func() {
					log.LogAttrs(context.Background(), tc.level, "hello world", slog.String("extra", "foo"))
				})
				require.Equal(t, tc.allocs, allocs, "expected the service and version attributes to add no allocations")
			})
		}

		t.Run(format.name+"/filtered", func(t *testing.T) {
			log := logger.New(io.Discard, testConfig(logger.LevelInfo, format.conf.ConsoleLog, format.conf.GoogleLog))
			allocs := testing.AllocsPerRun(100, func() {
				log.LogAttrs(context.Background(), logger.LevelDebug, "hello world", slog.String("extra", "foo"))
			})
			require.Zero(t, allocs, "expected filtered log records to not allocate")
		})
	}
}

func BenchmarkLogger(b *testing.B) {
	log := logger.New(io.Discard, testConfig(logger.LevelInfo, false, true))
	b.ReportAllocs()
	for b.Loop() {
		log.LogAttrs(context.Background(), slog.LevelInfo, "hello world", slog.String("extra", "foo"))
	}
}

const fatalEnv = "HONU_TEST_LOGGER_FATAL"

// restoreGlobal restores the global logger and level after the test completes.
func restoreGlobal(t *testing.T) {
	t.Helper()
	prev := slog.Default()
	prevLevel := logger.Level()
	t.Cleanup(func() {
		slog.SetDefault(prev)
		logger.SetLevel(prevLevel)
	})
}

// parseJSON parses the last log record from the buffer then resets the buffer.
func parseJSON(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	buf.Reset()

	require.NotEmpty(t, lines[len(lines)-1], "expected a log record to have been written")
	rec := make(map[string]any)
	require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &rec), "expected log output to be valid json")
	return rec
}
