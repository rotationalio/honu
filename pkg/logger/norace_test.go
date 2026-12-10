//go:build !race

package logger_test

// The race detector instruments allocations so allocation tests are skipped.
const raceEnabled = false
