package logger

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// Additional log levels beyond the four levels defined by slog (debug, info, warn, and
// error). These levels are spaced to leave room for intermediate levels in the same
// manner as the slog levels and preserve the trace, fatal and panic levels that were
// available in previous versions of honu.
const (
	LevelTrace = slog.Level(-8)
	LevelDebug = slog.LevelDebug
	LevelInfo  = slog.LevelInfo
	LevelWarn  = slog.LevelWarn
	LevelError = slog.LevelError
	LevelFatal = slog.Level(12)
	LevelPanic = slog.Level(16)
)

// ErrUnknownLevel is returned when a log level cannot be decoded or encoded.
var ErrUnknownLevel = errors.New("unknown log level")

// LevelDecoder deserializes the log level from a config string.
type LevelDecoder slog.Level

// Names of log levels for use in encoding/decoding from strings.
const (
	llPanic = "panic"
	llFatal = "fatal"
	llError = "error"
	llWarn  = "warn"
	llInfo  = "info"
	llDebug = "debug"
	llTrace = "trace"
)

// Decode implements confire Decoder interface.
func (ll *LevelDecoder) Decode(value string) error {
	value = strings.TrimSpace(strings.ToLower(value))
	switch value {
	case llPanic:
		*ll = LevelDecoder(LevelPanic)
	case llFatal:
		*ll = LevelDecoder(LevelFatal)
	case llError:
		*ll = LevelDecoder(LevelError)
	case llWarn:
		*ll = LevelDecoder(LevelWarn)
	case llInfo:
		*ll = LevelDecoder(LevelInfo)
	case llDebug:
		*ll = LevelDecoder(LevelDebug)
	case llTrace:
		*ll = LevelDecoder(LevelTrace)
	default:
		return fmt.Errorf("%w %q", ErrUnknownLevel, value)
	}
	return nil
}

// Encode converts the loglevel into a string for use in YAML and JSON
func (ll *LevelDecoder) Encode() (string, error) {
	switch slog.Level(*ll) {
	case LevelPanic:
		return llPanic, nil
	case LevelFatal:
		return llFatal, nil
	case LevelError:
		return llError, nil
	case LevelWarn:
		return llWarn, nil
	case LevelInfo:
		return llInfo, nil
	case LevelDebug:
		return llDebug, nil
	case LevelTrace:
		return llTrace, nil
	default:
		return "", fmt.Errorf("%w %d", ErrUnknownLevel, *ll)
	}
}

// Level returns the slog.Level represented by the decoder.
func (ll LevelDecoder) Level() slog.Level {
	return slog.Level(ll)
}

func (ll LevelDecoder) String() string {
	ls, _ := ll.Encode()
	return ls
}

// UnmarshalJSON implements json.Unmarshaler
func (ll *LevelDecoder) UnmarshalJSON(data []byte) error {
	var ls string
	if err := json.Unmarshal(data, &ls); err != nil {
		return err
	}
	return ll.Decode(ls)
}

// MarshalJSON implements json.Marshaler
func (ll LevelDecoder) MarshalJSON() ([]byte, error) {
	ls, err := ll.Encode()
	if err != nil {
		return nil, err
	}
	return json.Marshal(ls)
}
