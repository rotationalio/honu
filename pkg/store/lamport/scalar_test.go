package lamport_test

import (
	"bytes"
	"encoding/json"
	"io"
	"math/rand/v2"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	. "go.rtnl.ai/honu/pkg/store/lamport"
)

func TestScalar(t *testing.T) {
	zero := &Scalar{}
	one := &Scalar{1, 1}

	t.Run("IsZero", func(t *testing.T) {
		require.True(t, zero.IsZero(), "empty scalar is not zero")
		require.False(t, one.IsZero(), "1.1 should not be zero")
		require.False(t, (&Scalar{1, 0}).IsZero(), "1.0 should not be zero")
		require.False(t, (&Scalar{0, 1}).IsZero(), "0.1 should not be zero")
	})

	t.Run("Serialize", func(t *testing.T) {
		current := &Scalar{}
		for i := 0; i < 128; i++ {
			data, err := current.MarshalBinary()
			require.NoError(t, err, "could not marshal %s", current)

			cmpr := &Scalar{}
			err = cmpr.UnmarshalBinary(data)
			require.NoError(t, err, "could not unmarshal %d bytes", len(data))

			require.Equal(t, current, cmpr, "unmarshaled scalar does not match marshaled one")

			current = randNextScalar(current)
		}
	})

	t.Run("Text", func(t *testing.T) {
		current := &Scalar{}
		for i := 0; i < 128; i++ {
			data, err := current.MarshalText()
			require.NoError(t, err, "could not marshal %s", current)

			cmpr := &Scalar{}
			err = cmpr.UnmarshalText(data)
			require.NoError(t, err, "could not unmarshal %d bytes", len(data))

			require.Equal(t, current, cmpr, "unmarshaled scalar does not match marshaled one")

			current = randNextScalar(current)
		}
	})

	// Regression test: UnmarshalText parsed the VID as a 32 bit integer and panicked
	// when a PID or VID matched the format but did not fit, so a version in a request
	// could crash the handler. VIDs are 64 bit integers.
	t.Run("Limits", func(t *testing.T) {
		tests := []struct {
			text     string
			expected *Scalar
		}{
			{"4294967295.1", &Scalar{PID: 4294967295, VID: 1}},
			{"1.4294967296", &Scalar{PID: 1, VID: 4294967296}},
			{"1.18446744073709551615", &Scalar{PID: 1, VID: 18446744073709551615}},
			{"4294967296.1", nil},
			{"1.18446744073709551616", nil},
			{"99999999999999999999.1", nil},
		}

		for _, tc := range tests {
			t.Run(tc.text, func(t *testing.T) {
				vers := &Scalar{PID: 7, VID: 7}
				var err error
				require.NotPanics(t, func() { err = vers.UnmarshalText([]byte(tc.text)) }, "expected parsing a version not to panic")

				if tc.expected == nil {
					require.ErrorIs(t, err, ErrInvalidFormat, "expected a PID or VID that does not fit to be invalid")
					require.Equal(t, &Scalar{PID: 7, VID: 7}, vers, "expected an invalid version not to modify the scalar")
					return
				}

				require.NoError(t, err, "expected the largest PID and VID to parse")
				require.Equal(t, tc.expected, vers, "expected the version to be parsed")
			})
		}
	})

	t.Run("BadText", func(t *testing.T) {
		testCases := []string{
			"123",
			"a.b",
			"a.123",
			"1.abc",
			"",
			"1.1.1",
			"1.",
			".1",
		}

		for i, tc := range testCases {
			err := (&Scalar{}).UnmarshalText([]byte(tc))
			require.Error(t, err, "expected errror on test case %d", i)
		}
	})

	t.Run("Binary", func(t *testing.T) {
		vers := &Scalar{42, 198}
		data, err := vers.MarshalBinary()
		require.NoError(t, err, "could not marshal scalar as a binary value")
		// The binary format is a lani frame: the uvarint size of the encoding followed
		// by the uvarint PID and VID.
		require.Equal(t, []byte{0x03, 0x2a, 0xc6, 0x1}, data, "unexpected binary encoding of the scalar")
		require.Equal(t, 3, vers.Size(), "expected the scalar size to be the exact length of its encoding")
	})

	t.Run("Stream", func(t *testing.T) {
		scalars := []*Scalar{{}, {42, 198}, {1, 1 << 40}, {^uint32(0), ^uint64(0)}}

		var buf bytes.Buffer
		for _, s := range scalars {
			n, err := s.WriteTo(&buf)
			require.NoError(t, err, "could not write scalar %s to the stream", s)
			require.Equal(t, int64(1+s.Size()), n, "expected the frame to be the size byte followed by the scalar")
		}

		for _, s := range scalars {
			cmp := &Scalar{}
			_, err := cmp.ReadFrom(&buf)
			require.NoError(t, err, "could not read scalar %s from the stream", s)
			require.Equal(t, s, cmp, "scalar read from the stream does not match the original")
		}

		_, err := (&Scalar{}).ReadFrom(&buf)
		require.ErrorIs(t, err, io.EOF, "expected io.EOF when the stream is exhausted")
	})

	t.Run("JSON", func(t *testing.T) {
		s := &Scalar{}
		data := []byte(`"8.16"`)

		require.NoError(t, json.Unmarshal(data, s), "could not unmarshal s")
		require.Equal(t, &Scalar{8, 16}, s, "incorrect unmarshal")

		cmpt, err := json.Marshal(s)
		require.NoError(t, err, "could not marshal s")
		require.Equal(t, data, cmpt, "unexpected marshaled data")
	})
}

func TestCompare(t *testing.T) {
	testCases := []struct {
		a, b     *Scalar
		expected int
	}{
		{
			nil, nil, 0,
		},
		{
			&Scalar{}, &Scalar{}, 0,
		},
		{
			nil, &Scalar{}, 0,
		},
		{
			&Scalar{}, nil, 0,
		},
		{
			&Scalar{1, 1}, &Scalar{}, 1,
		},
		{
			&Scalar{}, &Scalar{1, 1}, -1,
		},
		{
			&Scalar{1, 2}, &Scalar{1, 1}, 1,
		},
		{
			&Scalar{1, 1}, &Scalar{1, 2}, -1,
		},
		{
			&Scalar{1, 1}, &Scalar{1, 1}, 0,
		},
		{
			&Scalar{2, 1}, &Scalar{1, 1}, 1,
		},
		{
			&Scalar{1, 1}, &Scalar{2, 1}, -1,
		},
		{
			&Scalar{2, 2}, &Scalar{2, 2}, 0,
		},
		{
			&Scalar{4, 4}, &Scalar{4, 9}, -1,
		},
		{
			&Scalar{1, 10}, &Scalar{10, 10}, -1,
		},
	}

	for i, tc := range testCases {
		require.Equal(t, tc.expected, Compare(tc.a, tc.b), "test case %d failed", i)

		// Handle semantic comparisons
		switch tc.expected {
		case 0:
			require.True(t, tc.a.Equals(tc.b), "test case %d equality failed", i)
			require.True(t, tc.b.Equals(tc.a), "test case %d equality failed", i)

			require.False(t, tc.a.Before(tc.b), "test case %d before failed", i)
			require.False(t, tc.b.Before(tc.a), "test case %d before failed", i)

			require.False(t, tc.a.After(tc.b), "test case %d after failed", i)
			require.False(t, tc.b.After(tc.a), "test case %d after failed", i)
		case 1:
			require.False(t, tc.a.Equals(tc.b), "test case %d equality failed", i)
			require.False(t, tc.b.Equals(tc.a), "test case %d equality failed", i)

			require.False(t, tc.a.Before(tc.b), "test case %d before failed", i)
			require.True(t, tc.b.Before(tc.a), "test case %d before failed", i)

			require.True(t, tc.a.After(tc.b), "test case %d after failed", i)
			require.False(t, tc.b.After(tc.a), "test case %d after failed", i)
		case -1:
			require.False(t, tc.a.Equals(tc.b), "test case %d equality failed", i)
			require.False(t, tc.b.Equals(tc.a), "test case %d equality failed", i)

			require.True(t, tc.a.Before(tc.b), "test case %d before failed", i)
			require.False(t, tc.b.Before(tc.a), "test case %d before failed", i)

			require.False(t, tc.a.After(tc.b), "test case %d after failed", i)
			require.True(t, tc.b.After(tc.a), "test case %d after failed", i)
		}

	}

}

func TestSort(t *testing.T) {
	// Create a list of random scalars
	scalars := make(Scalars, 128)
	for i := range scalars {
		scalars[i] = randScalar()
	}

	// Sort the scalars
	sort.Sort(scalars)

	// Ensure that the scalars are sorted
	for i := 1; i < len(scalars); i++ {
		require.True(t, Compare(scalars[i-1], scalars[i]) <= 0, "scalars[%d] is not before or equal to scalars[%d]", i-1, i)
	}
}

func randScalar() *Scalar {
	return &Scalar{
		PID: uint32(rand.Int32N(24)),
		VID: uint64(rand.Int64N(48)),
	}
}

func randNextScalar(prev *Scalar) *Scalar {
	s := &Scalar{}
	s.PID = uint32(rand.Int32N(24))
	s.VID = uint64(rand.Int64N(5)) + prev.VID

	if !prev.Before(s) {
		s.PID = prev.PID + 1
		if !prev.Before(s) {
			panic("failed to generate next scalar")
		}
	}
	return s
}

func TestETag(t *testing.T) {
	tests := []struct {
		version  Scalar
		expected string
	}{
		{Scalar{PID: 8, VID: 12}, `"8.12"`},
		{Scalar{}, `"0.0"`},
		{Scalar{PID: 4294967295, VID: 18446744073709551615}, `"4294967295.18446744073709551615"`},
	}

	for _, tc := range tests {
		t.Run(tc.expected, func(t *testing.T) {
			etag := tc.version.ETag()
			require.Equal(t, tc.expected, etag, "expected the ETag to be the version in double quotes")

			// The version between the quotes parses back to the same version.
			parsed := &Scalar{}
			require.NoError(t, parsed.UnmarshalText([]byte(etag[1:len(etag)-1])), "expected the quoted version to parse")
			require.Equal(t, tc.version, *parsed, "expected the ETag to round trip")
		})
	}
}

func TestParse(t *testing.T) {
	version, err := Parse("8.12")
	require.NoError(t, err, "expected a PID.VID version to parse")
	require.Equal(t, Scalar{PID: 8, VID: 12}, version, "expected the parsed version")

	version, err = Parse("4294967295.18446744073709551615")
	require.NoError(t, err, "expected the largest PID and VID to parse")
	require.Equal(t, Scalar{PID: 4294967295, VID: 18446744073709551615}, version, "expected the largest version")

	for _, value := range []string{"", "8", "8.", ".12", "a.b", "8.12.1", " 8.12", "-1.2", "4294967296.1", "1.18446744073709551616"} {
		version, err := Parse(value)
		require.ErrorIs(t, err, errors.ErrInvalidVersion, "expected %q not to parse as a version", value)
		require.Equal(t, Scalar{}, version, "expected a zero version when parsing fails")
	}
}
