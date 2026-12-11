package keys_test

import (
	"bytes"
	crand "crypto/rand"
	"math"
	"math/rand/v2"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	. "go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

func TestNewKey(t *testing.T) {
	oid := ulid.Make()
	vers := &lamport.Scalar{VID: 1, PID: 2}

	k := New(oid, vers)
	require.NotNil(t, k, "expected a key to be created")
	require.Equal(t, 29, len(k), "expected the key to be 29 bytes long")
	require.Equal(t, oid, k.ObjectID(), "expected the object ID to round trip through the key")
	require.Equal(t, *vers, k.Version(), "expected the version to round trip through the key")
}

// The key is laid out as oid::vid::pid::keyVersion so that every version of an object
// shares the raw object ID as its prefix and the key version is the final byte.
func TestKeyLayout(t *testing.T) {
	oid := ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}

	tests := []struct {
		name     string
		vers     *lamport.Scalar
		expected []byte
	}{
		{
			name: "NoVersion",
			vers: nil,
			expected: []byte{
				0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10,
				0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
				0x00, 0x00, 0x00, 0x00,
				0x01,
			},
		},
		{
			name: "Version",
			vers: &lamport.Scalar{VID: 0x0102030405060708, PID: 0x0a0b0c0d},
			expected: []byte{
				0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10,
				0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
				0x0a, 0x0b, 0x0c, 0x0d,
				0x01,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			k := New(oid, tc.vers)
			require.Equal(t, tc.expected, []byte(k), "expected the key to be laid out as oid::vid::pid::keyVersion")
			require.True(t, bytes.HasPrefix(k, oid[:]), "expected the key to start with the raw object ID")
		})
	}
}

// All versions of an object must sort together, before every version of the next
// object ID, so that the versions of an object can be scanned by prefix.
func TestKeyContiguous(t *testing.T) {
	first := ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}
	second := ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x11}

	versions := []*lamport.Scalar{
		nil,
		{VID: 1, PID: 1},
		{VID: 2, PID: 8},
		{VID: math.MaxUint64, PID: math.MaxUint32},
	}

	keyset := make(Keys, 0, 2*len(versions))
	for _, oid := range []ulid.ULID{second, first} {
		for _, vers := range versions {
			keyset = append(keyset, New(oid, vers))
		}
	}

	sort.Sort(keyset)

	for i, k := range keyset {
		expected := first
		if i >= len(versions) {
			expected = second
		}
		require.Equal(t, expected, k.ObjectID(), "expected key %d to belong to the object whose versions sort at that position", i)
	}
}

func TestKeyLexicographic(t *testing.T) {
	// For the same collection and object ID the keys should be lexicographically sorted
	// by the version to ensure that we can read the latest version either by choosing
	// the first item in a list of sorted keys or the last item.
	oid := ulid.Make()

	t.Run("Static", func(t *testing.T) {
		versions := lamport.Scalars{
			{PID: 1, VID: 1},
			{PID: 1, VID: 2},
			{PID: 1, VID: 3},
			{PID: 2, VID: 3},
			{PID: 3, VID: 3},
			{PID: 1, VID: 4},
			{PID: 4, VID: 4},
			{PID: 4, VID: 9},
			{PID: 1, VID: 10},
			{PID: 2, VID: 10},
			{PID: 2, VID: 10},
			{PID: 4, VID: 11},
			{PID: 13, VID: 11},
		}

		keyset := make(Keys, len(versions))
		for i, v := range versions {
			keyset[i] = New(oid, v)
		}

		// Ensure the keys are sorted both by monotonically increasing version and by
		// lexicographic byte order.
		for i := 1; i < len(keyset); i++ {
			versa, versb := keyset[i-1].Version(), keyset[i].Version()
			require.True(t, lamport.Compare(&versa, &versb) <= 0, "%s is not before %s version", versa.String(), versb.String())
			require.True(t, bytes.Compare(keyset[i-1][:], keyset[i][:]) <= 0, "keys[%d] (%s) is not less than or equal to keys[%d] (%s)", i-1, versa.String(), i, versb.String())
		}
	})

	t.Run("Random", func(t *testing.T) {
		keys := make(Keys, 512)
		vers := &lamport.Scalar{VID: 1, PID: 1}

		// Create a list of keys with monotonically increasing versions.
		for i := 0; i < len(keys); i++ {
			keys[i] = New(oid, vers)
			vers = randNextScalar(vers)
		}

		// Ensure the keys are sorted both by monotonically increasing version and by
		// lexicographic byte order.
		for i := 1; i < len(keys); i++ {
			versa, versb := keys[i-1].Version(), keys[i].Version()
			require.True(t, lamport.Compare(&versa, &versb) <= 0, "%s is not before %s version", versa.String(), versb.String())
			require.True(t, bytes.Compare(keys[i-1][:], keys[i][:]) <= 0, "keys[%d] (%s) is not less than or equal to keys[%d] (%s)", i-1, versa.String(), i, versb.String())
		}
	})

	t.Run("RandomSort", func(t *testing.T) {
		keys := make(Keys, 512)
		vers := &lamport.Scalar{VID: 1, PID: 1}

		// Create a list of keys with monotonically increasing versions.
		for i := 0; i < len(keys); i++ {
			keys[i] = New(oid, vers)
			vers = randNextScalar(vers)
		}

		sort.Sort(keys)

		// Ensure the keys are sorted both by monotonically increasing version and by
		// lexicographic byte order.
		for i := 1; i < len(keys); i++ {
			versa, versb := keys[i-1].Version(), keys[i].Version()
			require.True(t, lamport.Compare(&versa, &versb) <= 0, "%s is not before %s version", versa.String(), versb.String())
			require.True(t, bytes.Compare(keys[i-1][:], keys[i][:]) <= 0, "keys[%d] (%s) is not less than or equal to keys[%d] (%s)", i-1, versa.String(), i, versb.String())
		}
	})
}

func TestKeyCheck(t *testing.T) {
	oid := ulid.Make()
	vers := &lamport.Scalar{VID: 1, PID: 2}

	t.Run("Valid", func(t *testing.T) {
		k := New(oid, vers)
		require.NoError(t, k.Check())
	})

	t.Run("BadSize", func(t *testing.T) {
		badKey := Key(make([]byte, 42))
		require.ErrorIs(t, badKey.Check(), ErrBadSize)
	})

	t.Run("BadVersion", func(t *testing.T) {
		badKey := New(oid, vers)
		badKey[28] = 0x28
		require.ErrorIs(t, badKey.Check(), ErrBadVersion, "expected a key whose final byte is not the key version to fail the check")
	})
}

func TestObjectID(t *testing.T) {
	oid := ulid.Make()
	vers := &lamport.Scalar{VID: 80, PID: 122}

	t.Run("Ok", func(t *testing.T) {
		k := New(oid, vers)
		require.Equal(t, oid, k.ObjectID())
	})

	t.Run("Panics", func(t *testing.T) {
		badKey := Key(make([]byte, 42))
		require.Panics(t, func() {
			badKey.ObjectID()
		})
	})
}

func TestVersion(t *testing.T) {
	oid := ulid.Make()
	vers := &lamport.Scalar{VID: 5, PID: 1}

	t.Run("Ok", func(t *testing.T) {
		k := New(oid, vers)
		require.Equal(t, *vers, k.Version())
	})

	t.Run("Panics", func(t *testing.T) {
		badKey := Key(make([]byte, 42))
		require.Panics(t, func() {
			badKey.Version()
		})
	})
}

func TestObjectPrefix(t *testing.T) {
	oid := ulid.Make()
	vers := &lamport.Scalar{VID: 1, PID: 2}

	t.Run("Ok", func(t *testing.T) {
		k := New(oid, vers)
		prefix := k.ObjectPrefix()
		require.Len(t, prefix, 16, "expected the prefix to be the 16 byte object ID")
		require.Equal(t, oid, ulid.ULID(prefix), "expected the prefix to be the raw object ID")
	})

	t.Run("Panics", func(t *testing.T) {
		badKey := Key(make([]byte, 42))
		require.Panics(t, func() {
			badKey.ObjectPrefix()
		}, "expected a malformed key to panic")
	})
}

func TestObjectLimit(t *testing.T) {
	tests := []struct {
		name     string
		oid      ulid.ULID
		expected []byte
	}{
		{
			name:     "NoCarry",
			oid:      ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10},
			expected: []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x11},
		},
		{
			name:     "Carry",
			oid:      ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0xff},
			expected: []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x10, 0x00},
		},
		{
			name:     "MultipleCarry",
			oid:      ulid.ULID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0xff, 0xff, 0xff},
			expected: []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0e, 0x00, 0x00, 0x00},
		},
		{
			name:     "Zero",
			oid:      ulid.ULID{},
			expected: []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01},
		},
		{
			name:     "NoLimit",
			oid:      ulid.ULID{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
			expected: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			limit := New(tc.oid, &lamport.Scalar{VID: 1, PID: 2}).ObjectLimit()
			require.Equal(t, tc.expected, limit, "expected the limit to be the object ID incremented by one")
		})
	}

	t.Run("Panics", func(t *testing.T) {
		badKey := Key(make([]byte, 42))
		require.Panics(t, func() {
			badKey.ObjectLimit()
		}, "expected a malformed key to panic")
	})
}

func TestObjectRange(t *testing.T) {
	// Object IDs that end in 0xff check that the limit carries into the previous byte.
	oids := []ulid.ULID{
		{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10},
		{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0xff},
	}

	for _, oid := range oids {
		t.Run(oid.String(), func(t *testing.T) {
			k := New(oid, nil)
			prefix, limit := k.ObjectPrefix(), k.ObjectLimit()

			require.Equal(t, -1, bytes.Compare(prefix, k[:]), "expected the prefix to sort before the key")

			maxver := New(oid, &lamport.Scalar{VID: math.MaxUint64, PID: math.MaxUint32})
			require.Equal(t, 1, bytes.Compare(limit, maxver[:]), "expected the limit to sort after the maximum possible version")

			next := New(ulid.ULID(limit), nil)
			require.Equal(t, -1, bytes.Compare(limit, next[:]), "expected the limit to sort before the zero version of the next object")
		})
	}
}

func TestHasVersion(t *testing.T) {
	oid := ulid.Make()

	t.Run("Nil", func(t *testing.T) {
		k1 := New(oid, nil)
		require.False(t, k1.HasVersion())

		k2 := New(oid, &lamport.Scalar{})
		require.False(t, k2.HasVersion())
	})

	t.Run("NonNil", func(t *testing.T) {
		cases := [][]byte{
			{0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0xff},
			{0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0xff, 0x0},
			{0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0xff, 0x0, 0x0},
			{0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0xff, 0x0, 0x0, 0x0},
			{0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0xff, 0x0, 0x0, 0x0, 0x0},
			{0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0xff, 0x0, 0x0, 0x0, 0x0, 0x0},
			{0x0, 0x0, 0x0, 0x0, 0x0, 0xff, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
			{0x0, 0x0, 0x0, 0x0, 0xff, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
			{0x0, 0x0, 0x0, 0xff, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
			{0x0, 0x0, 0xff, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
			{0x0, 0xff, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
			{0xff, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
		}

		k1 := New(oid, nil)
		k2 := New(ulid.Null, nil)

		for _, vers := range cases {
			copy(k1[16:28], vers)
			copy(k2[16:28], vers)
			require.True(t, k1.HasVersion(), "expected a key with a non-zero version byte to have a version")
			require.True(t, k2.HasVersion(), "expected a null object key with a non-zero version byte to have a version")
		}
	})

	t.Run("Panics", func(t *testing.T) {
		badKey := Key(make([]byte, 26))
		require.Panics(t, func() {
			badKey.HasVersion()
		})
	})
}

func TestSort(t *testing.T) {
	keys := make(Keys, 128)
	for i := 0; i < 128; i++ {
		keys[i] = randKey()
	}

	sort.Sort(keys)

	for i := 1; i < len(keys); i++ {
		require.True(t, bytes.Compare(keys[i-1][:], keys[i][:]) <= 0, "keys[%d] is not less than or equal to keys[%d]", i-1, i)
	}
}

func randKey() Key {
	b := make([]byte, 29)
	crand.Read(b)
	return Key(b)
}

func randNextScalar(prev *lamport.Scalar) *lamport.Scalar {
	s := &lamport.Scalar{}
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
