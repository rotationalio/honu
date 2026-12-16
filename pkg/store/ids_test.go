package store_test

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/twmb/murmur3"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// Collection IDs are stored on disk and exchanged between replicas, so the derivation
// must never change. These fixed values catch a change to the hash library, the seed,
// the byte order, or the top bit.
func TestCollectionIDKnownAnswers(t *testing.T) {
	tests := []struct {
		name     string
		expected string // the ID bytes in hex
		str      string // the ID in its ULID string form
	}{
		{"vasps", "87d8e8ad03866f38f843fa3e3a838132", "47V3MAT0W6DWWFGGZT7RX8709J"},
		{"Vasps", "87d8e8ad03866f38f843fa3e3a838132", "47V3MAT0W6DWWFGGZT7RX8709J"},
		{"VASPS", "87d8e8ad03866f38f843fa3e3a838132", "47V3MAT0W6DWWFGGZT7RX8709J"},
		{"ducks", "b410b32fdcbac82c51aed66495213b06", "5M22SJZQ5TS0P53BPPCJAJ2ER6"},
		{"certreqs", "abfcdcd4df92d1f60763022607e90b28", "5BZKED9QWJT7V0ERR24R3YJ2S8"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id := store.CollectionID(tc.name)
			require.Equal(t, tc.expected, hex.EncodeToString(id[:]), "expected the derived ID of %q never to change", tc.name)
			require.Equal(t, tc.str, id.String(), "expected the string form of the derived ID of %q never to change", tc.name)
		})
	}
}

// The ID is the murmur3 x64 128-bit hash with seed 0, so the hash library must agree
// with the reference implementation. The reference output for this input is
// 6c1b07bc7bbc4be347939ac4a93c437a, which is the two 64-bit halves in little-endian
// byte order.
func TestMurmur3Reference(t *testing.T) {
	h1, h2 := murmur3.StringSum128("The quick brown fox jumps over the lazy dog")
	require.Equal(t, uint64(0xe34bbc7bbc071b6c), h1, "expected the first half of the hash to match the reference implementation")
	require.Equal(t, uint64(0x7a433ca9c49a9347), h2, "expected the second half of the hash to match the reference implementation")
}

func TestCollectionID(t *testing.T) {
	// A set of names large enough to make a property failure likely if one exists.
	names := make([]string, 0, 10000)
	for i := range cap(names) {
		names = append(names, fmt.Sprintf("collection_%d", i))
	}

	t.Run("Deterministic", func(t *testing.T) {
		for _, name := range names[:100] {
			require.Equal(t, store.CollectionID(name), store.CollectionID(name), "expected %q to always derive the same ID", name)
		}
	})

	// Names are hashed in their canonical form, so names that differ only in case or in
	// Unicode normalization derive the same ID.
	t.Run("CaseInsensitive", func(t *testing.T) {
		require.Equal(t, store.CollectionID("vasps"), store.CollectionID("Vasps"), "expected names that differ only in case to derive the same ID")
		require.Equal(t, store.CollectionID("vasps"), store.CollectionID("VASPS"), "expected names that differ only in case to derive the same ID")
		require.Equal(t, store.CollectionID("\u00e9l\u00e8ve"), store.CollectionID("E\u0301le\u0300ve"), "expected composed and decomposed names to derive the same ID")
		require.NotEqual(t, store.CollectionID("vasps"), store.CollectionID("vasp"), "expected different names to derive different IDs")
	})

	t.Run("Unique", func(t *testing.T) {
		seen := make(map[ulid.ULID]string, len(names))
		for _, name := range names {
			id := store.CollectionID(name)
			other, ok := seen[id]
			require.False(t, ok, "expected %q and %q to derive different IDs", name, other)
			seen[id] = name
		}
	})

	t.Run("NotSystem", func(t *testing.T) {
		for _, name := range names {
			id := store.CollectionID(name)
			require.NotZero(t, id[0]&0x80, "expected the top bit of the ID of %q to be set", name)
			require.False(t, bytes.HasPrefix(id[:], store.SystemPrefix[:]), "expected the ID of %q to be outside the system ID range", name)
		}
	})

	// The server parses a path parameter as an ID if it can and as a name otherwise,
	// so the string form of a derived ID must parse back to the ID and must never be a
	// valid collection name.
	t.Run("NotName", func(t *testing.T) {
		for _, name := range names {
			id := store.CollectionID(name)
			parsed, err := ulid.Parse(id.String())
			require.NoError(t, err, "expected the string form of the ID of %q to parse", name)
			require.Equal(t, id, parsed, "expected the string form of the ID of %q to parse back to the ID", name)
			require.ErrorIs(t, metadata.ValidateName(id.String()), errors.ErrNameDigitStart, "expected the string form of the ID of %q not to be a valid name", name)
		}
	})
}

// Index names are case-insensitive like collection names, so the ID of an index is
// derived from the canonical form of its name.
func TestIndexIDCaseInsensitive(t *testing.T) {
	turtles := store.CollectionID("turtles")
	require.Equal(t, store.IndexID(turtles, "country"), store.IndexID(turtles, "Country"), "expected index names that differ only in case to derive the same ID")
	require.Equal(t, store.IndexID(turtles, "country"), store.IndexID(turtles, "COUNTRY"), "expected index names that differ only in case to derive the same ID")
	require.NotEqual(t, store.IndexID(turtles, "country"), store.IndexID(store.CollectionID("ducks"), "country"), "expected the same index name in different collections to derive different IDs")
}

// Database IDs are derived like collection IDs: from the canonical name, outside the
// system ID range. The ID of the reef database is the example on the databases page of
// the documentation, so it must never change.
func TestDatabaseID(t *testing.T) {
	reef := store.DatabaseID("reef")
	require.Equal(t, "5FJZAP7ZR45VWHW37SFJ7R8Z8G", reef.String(), "expected the derived ID of the reef database never to change")
	require.Equal(t, reef, store.DatabaseID("REEF"), "expected database names that differ only in case to derive the same ID")
	require.Equal(t, store.CollectionID("reef"), reef, "expected database IDs to be derived in the same way as collection IDs")
	require.NotZero(t, reef[0]&0x80, "expected the top bit of the database ID to be set")
	require.False(t, bytes.HasPrefix(reef[:], store.SystemPrefix[:]), "expected the database ID to be outside the system ID range")
}
