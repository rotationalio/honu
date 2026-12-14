package metadata_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/metadata"
)

func TestCompression(t *testing.T) {
	var staticSize int
	staticSize += 1 // Algorithm (uint8)
	staticSize += 1 // Level (int64)

	// Create a test generic case and execute the tests
	testCase := &TestCase{
		Name:        "Compression",
		Fixture:     "compression.json",
		StaticSize:  staticSize,
		FixtureSize: 2,
		New:         func() TestObject { return &metadata.Compression{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}

func TestCompressionAlgorithm(t *testing.T) {
	testCase := &TestEnumCase{
		Name: "CompressionAlgorithm",
		Values: []TestEnum{
			metadata.None,
			metadata.GZIP,
			metadata.COMPRESS,
			metadata.DEFLATE,
			metadata.BROTLI,
			metadata.ZLIB,
			metadata.ZSTD,
			metadata.LZ4,
			metadata.SNAPPY,
			metadata.XZ,
		},
		Strings: []string{
			"NONE",
			"GZIP",
			"COMPRESS",
			"DEFLATE",
			"BROTLI",
			"ZLIB",
			"ZSTD",
			"LZ4",
			"SNAPPY",
			"XZ",
		},
		Unknowns: "UNKNOWN",
		ICase:    true,
		ISpace:   true,
		Parse:    func(s string) (TestEnum, error) { return metadata.ParseCompressionAlgorithm(s) },
		New:      func(i uint8) Serializable { val := metadata.CompressionAlgorithm(i); return &val },
	}

	t.Run("String", testCase.TestString)
	t.Run("StringBounds", testCase.TestStringBounds)
	t.Run("Parse", testCase.TestParse)
	t.Run("JSON", testCase.TestJSON)
}

// The codes of the existing algorithms are on disk and must not change when
// algorithms are added.
func TestCompressionAlgorithmCodes(t *testing.T) {
	codes := map[metadata.CompressionAlgorithm]uint8{
		metadata.None: 0, metadata.GZIP: 1, metadata.COMPRESS: 2, metadata.DEFLATE: 3, metadata.BROTLI: 4,
		metadata.ZLIB: 5, metadata.ZSTD: 6, metadata.LZ4: 7, metadata.SNAPPY: 8, metadata.XZ: 9,
	}
	for alg, code := range codes {
		require.Equal(t, code, alg.Value(), "the code of %s must not change", alg)
	}

	_, err := metadata.ParseCompressionAlgorithm("ZIP")
	require.ErrorIs(t, err, metadata.ErrUnknownCompressionAlgorithm, "an unknown name must be rejected with a defined error")

	out := &metadata.Compression{}
	require.NoError(t, json.Unmarshal([]byte(`{"algorithm": "zstd", "level": 19}`), out), "a new algorithm must decode from its name")
	require.Equal(t, &metadata.Compression{Algorithm: metadata.ZSTD, Level: 19}, out, "the algorithm and level must decode")
}
