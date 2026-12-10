package metadata

import "go.rtnl.ai/honu/pkg/lani"

// The lani package requires that Size() returns exactly the number of bytes that
// Encode writes; these helpers compute the encoded sizes of the variable length
// values that the metadata structs are composed of.

// Returns the number of bytes that lani.Encoder.Encode or EncodeString write for a
// byte slice or string of length n: the uvarint length prefix followed by the data.
func sizeBytes(n int) int {
	return lani.SizeUvarint(uint64(n)) + n
}

// Returns the number of decoded elements to preallocate for a list whose length was
// read from the data: the length is untrusted so it is capped to prevent corrupt or
// malicious data from forcing a large allocation; the list grows as it is decoded.
func preallocate(n uint64) int {
	return int(min(n, maxPreallocate))
}

const maxPreallocate = 64
