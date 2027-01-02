package metadata_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

func TestPeer(t *testing.T) {
	// Compute the static size of the Peer struct
	var staticSize int
	staticSize += 1 + 1 // PID and length of Name
	staticSize += 1     // Length of Addresses list
	staticSize += 1 + 1 // Length of Cluster and Network
	staticSize += 1     // Region
	staticSize += 1     // Version not nil bool
	staticSize += 2     // Created and Modified (time.Time)

	testCase := &TestCase{
		Name:        "Peer",
		Fixture:     "peer.json",
		StaticSize:  staticSize,
		FixtureSize: 112,
		New:         func() TestObject { return &metadata.Peer{} },
	}

	t.Run("StaticSize", testCase.TestStaticSize)
	t.Run("VariableSize", testCase.TestVariableSize)
	t.Run("Serialization", testCase.TestSerialization)
	t.Run("Binary", testCase.TestBinary)
	t.Run("Stream", testCase.TestStream)
	t.Run("Reuse", testCase.TestReuse)
}

func TestCanonicalAddress(t *testing.T) {
	tests := []struct {
		name     string
		address  string
		expected string // empty if the address is invalid
	}{
		{"hostname", "honu.example.com", "honu.example.com:3264"},
		{"hostname with port", "honu.example.com:443", "honu.example.com:443"},
		{"hostname in capitals", "Honu.Example.COM", "honu.example.com:3264"},
		{"trailing dot", "honu.example.com.", "honu.example.com:3264"},
		{"single label", "localhost", "localhost:3264"},
		{"pod of a headless service", "honu-0.honu.reef.svc.cluster.local", "honu-0.honu.reef.svc.cluster.local:3264"},
		{"pod by address", "10-1-2-3.reef.pod.cluster.local:3264", "10-1-2-3.reef.pod.cluster.local:3264"},
		{"ipv4", "10.0.1.5", "10.0.1.5:3264"},
		{"ipv4 with port", "10.0.1.5:8000", "10.0.1.5:8000"},
		{"ipv6", "2001:db8::1", "[2001:db8::1]:3264"},
		{"ipv6 in brackets", "[2001:db8::1]", "[2001:db8::1]:3264"},
		{"ipv6 with port", "[2001:DB8:0::1]:8000", "[2001:db8::1]:8000"},
		{"loopback", "127.0.0.1:3264", "127.0.0.1:3264"},
		{"empty", "", ""},
		{"only a port", ":3264", ""},
		{"empty port", "honu:", ""},
		{"port zero", "honu:0", ""},
		{"port too large", "honu:65536", ""},
		{"named port", "honu:https", ""},
		{"url", "https://honu.example.com", ""},
		{"path", "honu.example.com/v1", ""},
		{"space", "honu example.com", ""},
		{"empty label", "honu..example.com", ""},
		{"leading dash", "-honu.example.com", ""},
		{"long label", strings.Repeat("a", 64) + ".com", ""},
		{"long hostname", strings.Repeat("abcdefg.", 32) + "com", ""},
		{"mistyped ipv4", "10.0.0.300", ""},
		{"unspecified ipv4", "0.0.0.0:3264", ""},
		{"unspecified ipv6", "::", ""},
		{"zone", "fe80::1%eth0", ""},
		{"hostname in brackets", "[honu]", ""},
		{"too many colons", "honu:3264:3264", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := metadata.CanonicalAddress(tc.address)
			if tc.expected == "" {
				require.ErrorIs(t, err, errors.ErrInvalidAddress, "expected %q to be rejected", tc.address)
				return
			}

			require.NoError(t, err, "expected %q to be a valid address", tc.address)
			require.Equal(t, tc.expected, actual, "expected the canonical form of %q", tc.address)

			again, err := metadata.CanonicalAddress(actual)
			require.NoError(t, err, "expected the canonical form to be valid")
			require.Equal(t, actual, again, "expected the canonical form not to change")
		})
	}
}

// Checks that a peer reports every invalid field at once.
func TestPeerValidate(t *testing.T) {
	tests := []struct {
		name   string
		peer   *metadata.Peer
		fields []string
	}{
		{"valid", &metadata.Peer{PID: 8, Addresses: metadata.AddressList{"honu:3264"}}, nil},
		{"without a port", &metadata.Peer{PID: 8, Addresses: metadata.AddressList{"honu"}}, nil},
		{"zero pid", &metadata.Peer{Addresses: metadata.AddressList{"honu"}}, []string{"pid"}},
		{"no addresses", &metadata.Peer{PID: 8}, nil},
		{"invalid addresses", &metadata.Peer{Addresses: metadata.AddressList{"honu", "", "http://honu"}}, []string{"pid", "addresses[1]", "addresses[2]"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.peer.Validate()
			if tc.fields == nil {
				require.NoError(t, err, "a valid peer must not have validation errors")
				return
			}

			var verrs errors.ValidationErrors
			require.True(t, errors.As(err, &verrs), "an invalid peer must return validation errors so that every field is reported")

			fields := make([]string, 0, len(verrs))
			for _, field := range verrs {
				fields = append(fields, field.Field)
			}
			require.Equal(t, tc.fields, fields, "expected every invalid field to be reported")
		})
	}
}

func TestPeerEquals(t *testing.T) {
	base := func() *metadata.Peer {
		return &metadata.Peer{
			PID: 8, Name: "honu-a", Addresses: metadata.AddressList{"honu-a:3264", "10.0.1.5:3264"},
			Cluster: "reef-cluster", Network: "reef-vpc", Region: region.LKE_US_EAST_1A,
		}
	}

	stored := base()
	stored.Version = &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 3}}
	stored.Created, stored.Modified = time.Now(), time.Now()
	require.True(t, base().Equals(stored), "expected the version and timestamps not to be compared")

	testCases := []struct {
		name   string
		change func(*metadata.Peer)
	}{
		{"pid", func(p *metadata.Peer) { p.PID = 9 }},
		{"name", func(p *metadata.Peer) { p.Name = "honu-b" }},
		{"addresses", func(p *metadata.Peer) { p.Addresses = p.Addresses[:1] }},
		{"address order", func(p *metadata.Peer) { p.Addresses[0], p.Addresses[1] = p.Addresses[1], p.Addresses[0] }},
		{"cluster", func(p *metadata.Peer) { p.Cluster = "" }},
		{"network", func(p *metadata.Peer) { p.Network = "" }},
		{"region", func(p *metadata.Peer) { p.Region = region.UNKNOWN }},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			other := base()
			tc.change(other)
			require.False(t, base().Equals(other), "expected peers that differ in %s not to be equal", tc.name)
		})
	}

	var none *metadata.Peer
	require.True(t, none.Equals(nil), "expected two nil peers to be equal")
	require.False(t, base().Equals(nil), "expected a peer not to equal nil")
}

func TestPeerCanonicalize(t *testing.T) {
	peer := &metadata.Peer{Addresses: metadata.AddressList{"Honu", "10.0.1.5:8000", "honu:3264", "not valid"}}
	peer.Canonicalize()
	require.Equal(t, metadata.AddressList{"honu:3264", "10.0.1.5:8000", "not valid"}, peer.Addresses,
		"expected canonical addresses in order, without repeats, and with invalid ones kept for validation")

	empty := &metadata.Peer{}
	empty.Canonicalize()
	require.Nil(t, empty.Addresses, "expected a peer without addresses to keep a nil list")
}

func TestPeerID(t *testing.T) {
	require.Equal(t, ulid.MustParse("00000000000000000000000008"), (&metadata.Peer{PID: 8}).ID(), "expected the ID to be the zero-padded PID")
	require.Equal(t, ulid.ULID{12: 0x01, 13: 0x02, 14: 0x03, 15: 0x04}, (&metadata.Peer{PID: 0x01020304}).ID(), "expected the PID to be big-endian")
}

func TestPeerString(t *testing.T) {
	require.Equal(t, "honu-a", (&metadata.Peer{PID: 8, Name: "honu-a"}).String(), "expected a peer to be described by its name")
	require.Equal(t, "8", (&metadata.Peer{PID: 8}).String(), "expected a peer without a name to be described by its PID")
}

// Deleting a peer writes a tombstone version that keeps the identity of the peer and
// clears how to reach it.
func TestPeerTombstone(t *testing.T) {
	created := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	peer := &metadata.Peer{
		PID:       8,
		Name:      "honu-a",
		Addresses: metadata.AddressList{"honu:3264"},
		Cluster:   "reef-cluster",
		Network:   "reef-vpc",
		Region:    region.DEVELOPMENT,
		Version:   &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 3}, Region: region.DEVELOPMENT, Created: created},
		Created:   created,
		Modified:  created,
	}
	orig := *peer
	require.False(t, peer.IsTombstone(), "expected a live peer not to be a tombstone")

	peer.Tombstone(lamport.PID(11), region.LKE_US_EAST_1A)
	require.True(t, peer.IsTombstone(), "expected the peer to be a tombstone")
	require.Equal(t, lamport.Scalar{PID: 11, VID: 4}, peer.Version.Scalar, "expected the tombstone to be the next version")
	require.Equal(t, &orig.Version.Scalar, peer.Version.Parent, "expected the tombstone to follow the latest version")
	require.Equal(t, region.LKE_US_EAST_1A, peer.Version.Region, "expected the tombstone to be stamped with the region")
	require.Equal(t, peer.Version.Created, peer.Modified, "expected the modified time to be the time of the tombstone")

	require.Equal(t, orig.ID(), peer.ID(), "expected the tombstone to keep the ID")
	require.Equal(t, orig.PID, peer.PID, "expected the tombstone to keep the PID")
	require.Equal(t, orig.Name, peer.Name, "expected the tombstone to keep the name")
	require.Equal(t, orig.Created, peer.Created, "expected the tombstone to keep the created time")

	require.Nil(t, peer.Addresses, "expected the tombstone to clear the addresses")
	require.Empty(t, peer.Cluster, "expected the tombstone to clear the cluster")
	require.Empty(t, peer.Network, "expected the tombstone to clear the network")
	require.Equal(t, region.UNKNOWN, peer.Region, "expected the tombstone to clear the region of the peer")
}
