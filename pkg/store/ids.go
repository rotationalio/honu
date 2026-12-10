package store

import (
	"encoding/binary"

	"github.com/twmb/murmur3"
	"go.rtnl.ai/ulid"
)

// CollectionID derives the ID of a collection from its name, so that replicas that
// create a collection with the same name independently agree on its ID. Names are
// case-sensitive: the name is hashed exactly as given, so "vasps" and "Vasps" are
// different collections.
//
// The ID is the 128-bit murmur3 hash of the name (x64 variant, seed 0), with the first
// 64-bit half written big-endian into the first 8 bytes of the ID and the second half
// into the last 8 bytes. The top bit of the ID is then set, so that a derived ID can
// never fall in the system ID range, which starts with a 0x00 byte (see SystemPrefix).
// Because the top bit is set, the string form of a derived ID always starts with a
// digit from 4 to 7, which a valid collection name cannot start with.
//
// IDs are stored on disk and exchanged between replicas, so this derivation must
// never change.
func CollectionID(name string) (id ulid.ULID) {
	h1, h2 := murmur3.StringSum128(name)
	binary.BigEndian.PutUint64(id[:8], h1)
	binary.BigEndian.PutUint64(id[8:], h2)
	id[0] |= 0x80
	return id
}
