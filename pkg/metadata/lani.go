package metadata

import (
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/x/region"
)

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

// Returns the number of bytes that encodeRegions writes for the list of regions: the
// uvarint length of the list followed by the uvarint of each region code.
func sizeRegions(regions []region.Region) (s int) {
	s = lani.SizeUvarint(uint64(len(regions)))
	for _, r := range regions {
		s += lani.SizeUvarint(uint64(r))
	}
	return s
}

// Encodes a list of regions as its length followed by the code of each region. The
// region package does not depend on lani, so the list encoding is defined here.
func encodeRegions(e *lani.Encoder, regions []region.Region) (n int, err error) {
	var m int
	if m, err = e.EncodeUint64(uint64(len(regions))); err != nil {
		return n + m, err
	}
	n += m

	for _, r := range regions {
		if m, err = e.EncodeUint32(uint32(r)); err != nil {
			return n + m, err
		}
		n += m
	}
	return n, nil
}

// Decodes a list of regions written by encodeRegions. An empty list is decoded as nil
// so that a nil list round trips. Region codes are not validated so that a replica
// can store regions that were added in a newer version of the region package.
func decodeRegions(d *lani.Decoder) (regions []region.Region, err error) {
	var length uint64
	if length, err = d.DecodeUint64(); err != nil {
		return nil, err
	}

	if length == 0 {
		return nil, nil
	}

	regions = make(region.Regions, 0, preallocate(length))
	for i := uint64(0); i < length; i++ {
		var v uint32
		if v, err = d.DecodeUint32(); err != nil {
			return nil, err
		}
		regions = append(regions, region.Region(v))
	}
	return regions, nil
}
