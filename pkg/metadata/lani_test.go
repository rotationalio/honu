package metadata

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/x/region"
)

// The region list helpers are unexported, so they are tested from inside the package.
func TestRegionsEncoding(t *testing.T) {
	// region.List iterates over a map, so it is called once to keep a fixed order.
	all := region.List()

	testCases := []struct {
		name     string
		regions  region.Regions
		expected []region.Region
	}{
		{"Nil", nil, nil},
		{"Empty", region.Regions{}, nil},
		{"Single", region.Regions{region.LKE_US_EAST_1A}, region.Regions{region.LKE_US_EAST_1A}},
		{"All", all, all},
		{"UnknownCode", region.Regions{region.DEVELOPMENT, region.Region(9999999)}, region.Regions{region.DEVELOPMENT, region.Region(9999999)}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			size := sizeRegions(tc.regions)
			e := lani.NewEncoder(make([]byte, 0, size))

			n, err := encodeRegions(e, tc.regions)
			require.NoError(t, err, "expected the regions list to be encoded")
			require.Equal(t, size, n, "lani requires the size to be exactly the number of bytes encoded")

			data := e.Bytes()
			require.Len(t, data, size, "expected the encoder to hold exactly the encoded bytes")

			decoded, err := decodeRegions(lani.NewDecoder(data))
			require.NoError(t, err, "expected the encoded regions list to be decoded")
			require.Equal(t, tc.expected, decoded, "expected the regions list to round trip, with an empty list decoded as nil")
		})
	}

	t.Run("Corrupt", func(t *testing.T) {
		// Regression: an untrusted list length larger than the data must not be used
		// to allocate the list; decoding must fail without a panic.
		data := []byte{0x0b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f, 0x01, 0x02}
		regions, err := decodeRegions(lani.NewDecoder(data))
		require.Error(t, err, "expected an error decoding a regions list whose length exceeds the data")
		require.Nil(t, regions, "expected no regions to be returned when decoding fails")
	})
}
