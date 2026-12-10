package metadata_test

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/lani"
)

//===========================================================================
// Generic Tests for all Metadata types
//===========================================================================

type TestObject interface {
	lani.Encodable
	lani.Decodable
	encoding.BinaryMarshaler
	encoding.BinaryUnmarshaler
	io.WriterTo
	io.ReaderFrom
}

type TestCase struct {
	Name        string
	Fixture     string
	StaticSize  int
	FixtureSize int
	New         func() TestObject
}

func (tc *TestCase) TestStaticSize(t *testing.T) {
	t.Helper()
	obj := tc.New()
	require.Equal(t, tc.StaticSize, obj.Size(), "expected zero valued %s to have a static size of %d bytes", tc.Name, tc.StaticSize)
}

func (tc *TestCase) TestVariableSize(t *testing.T) {
	t.Helper()
	obj := tc.New()
	loadFixture(t, tc.Fixture, obj)
	require.Equal(t, tc.FixtureSize, obj.Size(), "expected %s to have a size of %d bytes as computed from fixture", tc.Name, tc.FixtureSize)
}

func (tc *TestCase) TestSerialization(t *testing.T) {
	t.Helper()
	obj := tc.New()
	loadFixture(t, tc.Fixture, obj)

	data, err := lani.Marshal(obj)
	require.NoError(t, err, "could not marshal %s", tc.Name)

	// lani requires Size to be exact; the frame is the uvarint size then the encoding.
	size := obj.Size()
	require.Len(t, data, lani.SizeUvarint(uint64(size))+size, "expected %s marshaled frame length to match its Size", tc.Name)

	cmp := tc.New()
	err = lani.Unmarshal(data, cmp)
	require.NoError(t, err, "could not unmarshal %s", tc.Name)
	require.Equal(t, obj, cmp, "deserialized %s does not match original", tc.Name)
}

// Tests the encoding.BinaryMarshaler and encoding.BinaryUnmarshaler interfaces.
func (tc *TestCase) TestBinary(t *testing.T) {
	t.Helper()
	obj := tc.New()
	loadFixture(t, tc.Fixture, obj)

	data, err := obj.MarshalBinary()
	require.NoError(t, err, "could not marshal %s as binary", tc.Name)

	expected, err := lani.Marshal(obj)
	require.NoError(t, err, "could not marshal %s with lani", tc.Name)
	require.Equal(t, expected, data, "expected MarshalBinary to produce the same bytes as lani.Marshal for %s", tc.Name)

	cmp := tc.New()
	require.NoError(t, cmp.UnmarshalBinary(data), "could not unmarshal %s from binary", tc.Name)
	require.Equal(t, obj, cmp, "binary unmarshaled %s does not match original", tc.Name)

	// Trailing data must be rejected to detect corruption.
	require.ErrorIs(t, tc.New().UnmarshalBinary(append(data, 0x00)), lani.ErrTrailingData, "expected trailing data after %s to be rejected", tc.Name)

	// Truncated data must be rejected without a panic.
	require.Error(t, tc.New().UnmarshalBinary(data[:len(data)-1]), "expected truncated %s data to be rejected", tc.Name)
}

// Tests the io.WriterTo and io.ReaderFrom interfaces by writing multiple frames to a
// stream and reading them back in order.
func (tc *TestCase) TestStream(t *testing.T) {
	t.Helper()
	objs := []TestObject{tc.New(), tc.New(), tc.New()}
	loadFixture(t, tc.Fixture, objs[0])
	loadFixture(t, tc.Fixture, objs[2])

	var (
		buf     bytes.Buffer
		written int64
	)

	for _, obj := range objs {
		n, err := obj.WriteTo(&buf)
		require.NoError(t, err, "could not write %s to the stream", tc.Name)

		size := obj.Size()
		require.Equal(t, int64(lani.SizeUvarint(uint64(size))+size), n, "expected WriteTo to report the number of bytes in the %s frame", tc.Name)
		written += n
	}
	require.Equal(t, written, int64(buf.Len()), "expected the stream to contain every byte written")

	var read int64
	for i, obj := range objs {
		cmp := tc.New()
		n, err := cmp.ReadFrom(&buf)
		require.NoError(t, err, "could not read %s %d from the stream", tc.Name, i)
		require.Equal(t, obj, cmp, "read %s %d does not match the original", tc.Name, i)
		read += n
	}
	require.Equal(t, written, read, "expected ReadFrom to read exactly the bytes that were written")

	// The stream is exhausted so no more frames can be read.
	n, err := tc.New().ReadFrom(&buf)
	require.ErrorIs(t, err, io.EOF, "expected io.EOF when no more %s frames are in the stream", tc.Name)
	require.Zero(t, n, "expected no bytes to be read from an exhausted stream")
}

// Regression test: decoding into an object that was previously decoded must not
// leave behind any state (e.g. list entries) from the previous decoding.
func (tc *TestCase) TestReuse(t *testing.T) {
	t.Helper()
	obj := tc.New()
	loadFixture(t, tc.Fixture, obj)

	full, err := obj.MarshalBinary()
	require.NoError(t, err, "could not marshal fixture %s", tc.Name)

	empty, err := tc.New().MarshalBinary()
	require.NoError(t, err, "could not marshal zero valued %s", tc.Name)

	reused := tc.New()
	require.NoError(t, reused.UnmarshalBinary(full), "could not unmarshal fixture %s", tc.Name)
	require.NoError(t, reused.UnmarshalBinary(empty), "could not unmarshal zero valued %s into reused object", tc.Name)

	expected := tc.New()
	require.NoError(t, expected.UnmarshalBinary(empty), "could not unmarshal zero valued %s", tc.Name)
	require.Equal(t, expected, reused, "expected reused %s to contain no state from the previous decoding", tc.Name)
}

func loadFixture(t testing.TB, name string, v any) {
	t.Helper()
	path := filepath.Join("testdata", name)
	f, err := os.Open(path)
	require.NoError(t, err, "could not open %s", path)
	defer f.Close()

	err = json.NewDecoder(f).Decode(v)
	require.NoError(t, err, "could not decode %s", path)
}

//===========================================================================
// Generic Tests for all Metadata Enums
//===========================================================================

type TestEnum interface {
	fmt.Stringer
	Value() uint8
}

type Serializable interface {
	TestEnum
	json.Marshaler
	json.Unmarshaler
}

type TestEnumCase struct {
	Name     string     // name of the enum
	Values   []TestEnum // the ordered enum values
	Strings  []string   // the expected string representations (same order as values)
	Invalid  []string   // invalid strings that should error on unmarshaling/parse
	Unknowns string     // the expected string representation of unknown or zero value
	ICase    bool       // whether the enum is case insensitive (adds lower case reprs to parse)
	ISpace   bool       // whether the enum is space insensitive (adds space reprs to parse)

	// Parsing function for the enum
	Parse func(string) (TestEnum, error)
	New   func(uint8) Serializable
}

func (tc *TestEnumCase) TestString(t *testing.T) {
	t.Helper()
	for i, val := range tc.Values {
		require.Equal(t, tc.Strings[i], val.String(), "expected %s to have string representation %q", tc.Name, tc.Strings[i])
	}
}

func (tc *TestEnumCase) TestStringBounds(t *testing.T) {
	t.Helper()
	max := uint8(0)
	min := uint8(255)

	for i := range tc.Values {
		if uint8(i) > max {
			max = uint8(i)
		}
		if uint8(i) < min {
			min = uint8(i)
		}
	}

	// Test one above the max
	above := tc.New(max + 1)
	require.Equal(t, tc.Unknowns, above.String(), "expected %s to have string representation %q for unknown value", tc.Name, tc.Unknowns)

	// Test zero value
	if min > 0 {
		zero := tc.New(0)
		require.Equal(t, tc.Unknowns, zero.String(), "expected %s to have string representation %q for zero value", tc.Name, tc.Unknowns)
	}
}

func (tc *TestEnumCase) TestParse(t *testing.T) {
	t.Helper()
	t.Run("Valid", func(t *testing.T) {
		type testCase struct {
			input    string
			expected TestEnum
		}

		tests := make([]testCase, 0, len(tc.Values)*3)

		// Add all the string representations
		for i, str := range tc.Strings {
			expected := tc.Values[i]
			tests = append(tests, testCase{input: str, expected: expected})
			if tc.ICase {
				tests = append(tests, testCase{input: strings.ToLower(str), expected: expected})
				tests = append(tests, testCase{input: strings.ToUpper(str), expected: expected})
			}
			if tc.ISpace {
				tests = append(tests, testCase{input: addSpaces(str), expected: expected})
			}
		}

		for _, test := range tests {
			actual, err := tc.Parse(test.input)
			require.NoError(t, err, "expected no error parsing input %q", test.input)
			require.Equal(t, test.expected, actual, "expected %q to parse to %v", test.input, test.expected)
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		invalid := []string{"", "foo", "bar", "123", "INVALID"}
		invalid = append(invalid, tc.Invalid...)
		for _, input := range invalid {
			_, err := tc.Parse(input)
			require.Error(t, err, "expected error parsing invalid input %q", input)
		}
	})
}

func (tc *TestEnumCase) TestJSON(t *testing.T) {
	t.Helper()
	// Test marshaling
	for _, val := range tc.Values {
		orig := tc.New(val.Value())
		data, err := json.Marshal(orig)
		require.NoError(t, err, "could not marshal %s value %q", tc.Name, orig.String())

		cmp := tc.New(0)
		err = json.Unmarshal(data, &cmp)
		require.NoError(t, err, "could not unmarshal %s value %q", tc.Name, orig.String())
		require.Equal(t, orig, cmp, "unmarshaled %s does not match original", tc.Name)
	}
}

func addSpaces(s string) string {
	fn := strings.Repeat(" ", rand.Intn(8))
	bn := strings.Repeat(" ", rand.Intn(4))
	return fn + s + bn
}
