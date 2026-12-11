package api

import (
	"go.rtnl.ai/honu/pkg/lani"
)

//===========================================================================
// Helpers
//===========================================================================

// Returns the number of bytes that lani.Encoder.EncodeString writes for s: the uvarint
// length prefix followed by the bytes of the string.
func sizeString(s string) int {
	return lani.SizeUvarint(uint64(len(s))) + len(s)
}

// Returns the number of detail errors to preallocate for a list whose length was read
// from the data. The length is untrusted, so it is capped to prevent corrupt or
// malicious data from forcing a large allocation; the list grows as it is decoded.
func preallocate(n uint64) int {
	return int(min(n, maxPreallocate))
}

const maxPreallocate = 64
