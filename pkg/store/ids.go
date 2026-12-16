package store

import (
	"encoding/binary"

	"github.com/twmb/murmur3"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/ulid"
)

// CollectionID derives the ID of a collection from its name, so that replicas that
// create a collection with the same name independently agree on its ID. Names are
// case-insensitive: the canonical form of the name is hashed (see
// metadata.CanonicalName), so "vasps" and "Vasps" are the same collection.
//
// The ID is the 128-bit murmur3 hash of the canonical name (x64 variant, seed 0), with
// the first 64-bit half written big-endian into the first 8 bytes of the ID and the
// second half into the last 8 bytes. The top bit of the ID is then set, so that a derived ID can
// never fall in the system ID range, which starts with a 0x00 byte (see SystemPrefix).
// Because the top bit is set, the string form of a derived ID always starts with a
// digit from 4 to 7, which a valid collection name cannot start with.
//
// IDs are stored on disk and exchanged between replicas, so this derivation must
// never change.
func CollectionID(name string) (id ulid.ULID) {
	return nameID(name)
}

// DatabaseID derives the ID of a database from its name in the same way as
// CollectionID, so that replicas that create a database with the same name
// independently agree on its ID. Database names are case-insensitive. The ID is the key
// of the database's record in the databases collection of the system database.
//
// IDs are stored on disk and exchanged between replicas, so this derivation must
// never change.
func DatabaseID(name string) (id ulid.ULID) {
	return nameID(name)
}

// Derives an ID from the canonical form of a name, as described by CollectionID.
func nameID(name string) (id ulid.ULID) {
	h1, h2 := murmur3.StringSum128(metadata.CanonicalName(name))
	binary.BigEndian.PutUint64(id[:8], h1)
	binary.BigEndian.PutUint64(id[8:], h2)
	id[0] |= 0x80
	return id
}

// IndexID derives the ID of an index from the ID of its collection and the name of the
// index, so that replicas that create the collection independently agree on the IDs of
// its indexes, and indexes with the same name in different collections have different
// IDs. The ID names the nested bucket that holds the index entries in the collection.
// Index names are case-insensitive, like collection names.
//
// The ID is derived like CollectionID, from the 128-bit murmur3 hash of the 16 bytes of
// the collection ID followed by the canonical name, with the top bit set. IDs are stored
// on disk, so this derivation must never change.
func IndexID(collectionID ulid.ULID, name string) (id ulid.ULID) {
	name = metadata.CanonicalName(name)
	data := make([]byte, 0, len(collectionID)+len(name))
	data = append(data, collectionID[:]...)
	data = append(data, name...)

	h1, h2 := murmur3.Sum128(data)
	binary.BigEndian.PutUint64(id[:8], h1)
	binary.BigEndian.PutUint64(id[8:], h2)
	id[0] |= 0x80
	return id
}
