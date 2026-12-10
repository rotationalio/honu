// Package logger initializes the global slog logger for honu on import. By default
// the logger writes JSON to stdout at the info level and includes the service name and
// version on every log record. Call Configure once the configuration has been loaded
// to set the log level, enable human readable console logging, or enable Google Cloud
// Logging field names and severities.
package logger

import (
	"context"
	"io"
	"log/slog"
	"os"

	"go.rtnl.ai/honu/pkg"
)

// Field keys that are added to every log record by the global logger.
const (
	ServiceKey = "service"
	VersionKey = "version"
	ErrorKey   = "error"
)

// Google Cloud Logging severities and field keys used when Google logging is enabled.
// See: https://cloud.google.com/logging/docs/structured-logging
const (
	GCPAlertLevel    = "ALERT"
	GCPCriticalLevel = "CRITICAL"
	GCPErrorLevel    = "ERROR"
	GCPWarningLevel  = "WARNING"
	GCPInfoLevel     = "INFO"
	GCPDebugLevel    = "DEBUG"

	GCPFieldKeySeverity = "severity"
	GCPFieldKeyMsg      = "message"
	GCPFieldKeyTime     = "time"
)

// Level names used when Google logging is not enabled; these extend the slog names
// so that the trace, fatal, and panic levels are not rendered as e.g. "ERROR+4".
const (
	TraceLevelName = "TRACE"
	DebugLevelName = "DEBUG"
	InfoLevelName  = "INFO"
	WarnLevelName  = "WARN"
	ErrorLevelName = "ERROR"
	FatalLevelName = "FATAL"
	PanicLevelName = "PANIC"
)

// Config specifies how the global logger is configured. It is embedded into the honu
// config.Config struct so that it is processed from the environment by confire; the
// env tags (combined with the honu prefix) ensure the environment variables are named
// HONU_LOG_LEVEL, HONU_CONSOLE_LOG, and HONU_GOOGLE_LOG.
type Config struct {
	LogLevel   LevelDecoder `env:"LOG_LEVEL" default:"info" desc:"specify the verbosity of logging (trace, debug, info, warn, error, fatal, panic)"`
	ConsoleLog bool         `env:"CONSOLE_LOG" default:"false" desc:"if true logs human readable text output instead of json"`
	GoogleLog  bool         `env:"GOOGLE_LOG" default:"false" desc:"if true uses google cloud logging field names and severity levels"`
}

// GetLogLevel returns the configured log level as a slog.Level.
func (c Config) GetLogLevel() slog.Level {
	return c.LogLevel.Level()
}

// level is the global log level, modified by Configure.
var level slog.LevelVar

func init() {
	level.Set(LevelInfo)
	slog.SetDefault(newLogger(os.Stdout, &level, false, false))
}

// Configure sets the log level and output format of the global logger.
func Configure(conf Config) {
	level.Set(conf.GetLogLevel())
	slog.SetDefault(newLogger(os.Stdout, &level, conf.ConsoleLog, conf.GoogleLog))
}

// SetLevel modifies the level of the global logger.
func SetLevel(lvl slog.Level) {
	level.Set(lvl)
}

// Level returns the current level of the global logger.
func Level() slog.Level {
	return level.Level()
}

// Default returns the global logger (the slog default logger).
func Default() *slog.Logger {
	return slog.Default()
}

// New creates a logger that writes to w using the configuration, including the
// service and version attributes. Primarily used for testing, the global logger should
// be configured with Configure instead.
func New(w io.Writer, conf Config) *slog.Logger {
	return newLogger(w, conf.GetLogLevel(), conf.ConsoleLog, conf.GoogleLog)
}

// NewHandler creates a slog handler that writes to w at the specified level. If
// console is true, human readable text is written, otherwise JSON. If google is true,
// field names and severity levels are rewritten for Google Cloud Logging.
func NewHandler(w io.Writer, lvl slog.Leveler, console, google bool) slog.Handler {
	opts := &slog.HandlerOptions{Level: lvl, ReplaceAttr: replaceAttr}
	if google {
		opts.ReplaceAttr = replaceGCPAttr
	}

	if console {
		return slog.NewTextHandler(w, opts)
	}
	return slog.NewJSONHandler(w, opts)
}

// The service and version attributes are added to the handler once so that they are
// preformatted and do not require allocations on each log call.
func newLogger(w io.Writer, lvl slog.Leveler, console, google bool) *slog.Logger {
	handler := NewHandler(w, lvl, console, google).WithAttrs([]slog.Attr{
		slog.String(ServiceKey, pkg.ServiceName),
		slog.String(VersionKey, pkg.Version(false)),
	})
	return slog.New(handler)
}

//===========================================================================
// Logging helpers
//===========================================================================

// Err returns an attribute for the specified error using the standard error key.
func Err(err error) slog.Attr {
	return slog.Any(ErrorKey, err)
}

// Log a message at the specified level with the global logger.
func Log(ctx context.Context, lvl slog.Level, msg string, attrs ...slog.Attr) {
	slog.Default().LogAttrs(ctx, lvl, msg, attrs...)
}

// Trace logs a message at the trace level with the global logger.
func Trace(msg string, attrs ...slog.Attr) {
	slog.Default().LogAttrs(context.Background(), LevelTrace, msg, attrs...)
}

// Debug logs a message at the debug level with the global logger.
func Debug(msg string, attrs ...slog.Attr) {
	slog.Default().LogAttrs(context.Background(), LevelDebug, msg, attrs...)
}

// Info logs a message at the info level with the global logger.
func Info(msg string, attrs ...slog.Attr) {
	slog.Default().LogAttrs(context.Background(), LevelInfo, msg, attrs...)
}

// Warn logs a message at the warn level with the global logger.
func Warn(msg string, attrs ...slog.Attr) {
	slog.Default().LogAttrs(context.Background(), LevelWarn, msg, attrs...)
}

// Error logs a message at the error level with the global logger.
func Error(msg string, attrs ...slog.Attr) {
	slog.Default().LogAttrs(context.Background(), LevelError, msg, attrs...)
}

// Fatal logs a message at the fatal level with the global logger then exits with
// status code 1.
func Fatal(msg string, attrs ...slog.Attr) {
	slog.Default().LogAttrs(context.Background(), LevelFatal, msg, attrs...)
	os.Exit(1)
}

// Panic logs a message at the panic level with the global logger then panics.
func Panic(msg string, attrs ...slog.Attr) {
	slog.Default().LogAttrs(context.Background(), LevelPanic, msg, attrs...)
	panic(msg)
}

//===========================================================================
// Attribute rewriting
//===========================================================================

// replaceAttr renders level names (including custom levels) as constant strings.
func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.LevelKey && a.Value.Kind() == slog.KindAny {
		if lvl, ok := a.Value.Any().(slog.Level); ok {
			a.Value = slog.StringValue(LevelName(lvl))
		}
	}
	return a
}

// replaceGCPAttr renames the level and message keys and maps levels to severities as
// required by Google Cloud Logging.
func replaceGCPAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) != 0 {
		return a
	}

	switch a.Key {
	case slog.LevelKey:
		if a.Value.Kind() != slog.KindAny {
			return a
		}
		if lvl, ok := a.Value.Any().(slog.Level); ok {
			return slog.String(GCPFieldKeySeverity, GCPSeverity(lvl))
		}
	case slog.MessageKey:
		a.Key = GCPFieldKeyMsg
	case slog.TimeKey:
		a.Key = GCPFieldKeyTime
	}
	return a
}

// LevelName returns the name of the level, including the honu custom levels.
func LevelName(lvl slog.Level) string {
	switch {
	case lvl < LevelDebug:
		return TraceLevelName
	case lvl < LevelInfo:
		return DebugLevelName
	case lvl < LevelWarn:
		return InfoLevelName
	case lvl < LevelError:
		return WarnLevelName
	case lvl < LevelFatal:
		return ErrorLevelName
	case lvl < LevelPanic:
		return FatalLevelName
	default:
		return PanicLevelName
	}
}

// GCPSeverity maps the slog level to a Google Cloud Logging severity.
func GCPSeverity(lvl slog.Level) string {
	switch {
	case lvl < LevelInfo:
		return GCPDebugLevel
	case lvl < LevelWarn:
		return GCPInfoLevel
	case lvl < LevelError:
		return GCPWarningLevel
	case lvl < LevelFatal:
		return GCPErrorLevel
	case lvl < LevelPanic:
		return GCPCriticalLevel
	default:
		return GCPAlertLevel
	}
}
