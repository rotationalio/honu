//go:build race

package lani

// The race detector makes a sync.Pool drop some of the items that are put into
// it, so the tests that count the allocations of pooled encoders, decoders and
// read buffers are skipped when it is enabled.
const raceEnabled = true
