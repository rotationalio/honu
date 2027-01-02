package server

import (
	"crypto/x509"
	"net"
	"net/netip"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/metadata"
)

func TestDiscoverAddresses(t *testing.T) {
	ips := func(values ...string) (out []netip.Addr) {
		for _, value := range values {
			out = append(out, netip.MustParseAddr(value))
		}
		return out
	}
	machine := ips("127.0.0.1", "::1", "fe80::1", "169.254.1.1", "203.0.113.7", "10.0.1.5", "2001:db8::5", "fd00::5", "0.0.0.0", "224.0.0.1")
	every := metadata.AddressList{"10.0.1.5:8000", "[fd00::5]:8000", "203.0.113.7:8000", "[2001:db8::5]:8000", "honu-a.example.com:8000"}

	tests := []struct {
		name     string
		listen   string
		hostname string
		ips      []netip.Addr
		expected metadata.AddressList
	}{
		{"every ipv4 interface", "0.0.0.0:8000", "Honu-A.example.com", machine, every},
		{"every interface", "[::]:8000", "honu-a.example.com", machine, every},
		{"localhost is left out", "[::]:8000", "localhost", ips("10.0.1.5"), metadata.AddressList{"10.0.1.5:8000"}},
		{"invalid hostname", "[::]:8000", "honu a", ips("10.0.1.5"), metadata.AddressList{"10.0.1.5:8000"}},
		{"no hostname", "[::]:8000", "", ips("10.0.1.5", "10.0.1.5"), metadata.AddressList{"10.0.1.5:8000"}},
		{"one address", "10.0.1.6:8000", "honu-a", machine, metadata.AddressList{"10.0.1.6:8000"}},
		{"mapped address", "[::ffff:10.0.1.6]:8000", "honu-a", machine, metadata.AddressList{"10.0.1.6:8000"}},
		{"loopback only", "127.0.0.1:8000", "honu-a", machine, nil},
		{"nothing", "[::]:8000", "", ips("127.0.0.1"), nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual := discoverAddresses(netip.MustParseAddrPort(tc.listen), tc.hostname, tc.ips)
			require.Equal(t, tc.expected, actual, "expected the addresses that other machines can connect to")
		})
	}
}

func TestInterfaceAddresses(t *testing.T) {
	ips, err := interfaceAddresses()
	require.NoError(t, err, "expected the network interfaces to be read")
	for _, ip := range ips {
		require.True(t, reachable(ip), "expected %s to be an address that other machines can connect to", ip)
	}
}

func TestCertifiedAddresses(t *testing.T) {
	leaf := certstest.NewCA(t, 0).Issue(t, func(c *x509.Certificate) {
		c.DNSNames = []string{"honu-a", "*.reef.svc.cluster.local"}
		c.IPAddresses = []net.IP{net.ParseIP("10.0.1.5"), net.ParseIP("2001:db8::5")}
	}).Leaf

	covered, uncovered := certifiedAddresses(leaf, metadata.AddressList{
		"10.0.1.6:3264", "[2001:db8::5]:3264", "honu-a:3264", "honu-b:3264",
		"honu.reef.svc.cluster.local:3264", "10.0.1.5:8000",
	})
	require.Equal(t, metadata.AddressList{"[2001:db8::5]:3264", "honu-a:3264", "honu.reef.svc.cluster.local:3264", "10.0.1.5:8000"}, covered,
		"expected the names and addresses of the certificate, in order")
	require.Equal(t, metadata.AddressList{"10.0.1.6:3264", "honu-b:3264"}, uncovered, "expected the other addresses")
}

func TestAdvertisedAddresses(t *testing.T) {
	listen := &net.TCPAddr{IP: net.ParseIP("10.0.1.6"), Port: 8000}
	configured := func(c *config.Config) {
		c.AdvertiseAddr = []string{"localhost", " honu-b.example.com:443"}
	}

	t.Run("Configured", func(t *testing.T) {
		srv, _ := newServer(t, configured)
		require.Equal(t, metadata.AddressList{"localhost:3264", "honu-b.example.com:443"}, srv.advertisedAddresses(listen),
			"expected only the configured addresses")
	})

	t.Run("Discovered", func(t *testing.T) {
		srv, _ := newServer(t)
		require.Equal(t, metadata.AddressList{"10.0.1.6:8000"}, srv.advertisedAddresses(listen), "expected the address that is listened on")
	})

	t.Run("EveryInterface", func(t *testing.T) {
		srv, _ := newServer(t)
		hostname, err := os.Hostname()
		require.NoError(t, err, "could not get the hostname")
		ips, err := interfaceAddresses()
		require.NoError(t, err, "could not read the network interfaces")

		every := &net.TCPAddr{IP: net.IPv6unspecified, Port: 8000}
		require.Equal(t, discoverAddresses(every.AddrPort(), hostname, ips), srv.advertisedAddresses(every),
			"expected the addresses of this machine")
	})

	t.Run("TLS", func(t *testing.T) {
		// The test certificate covers localhost and the loopback addresses.
		chain := certstest.NewCA(t, 0).Issue(t).WriteFile(t)
		srv, _ := newServer(t, configured, func(c *config.Config) { c.TLS.ChainPath = chain })
		require.Equal(t, metadata.AddressList{"localhost:3264"}, srv.advertisedAddresses(listen),
			"expected the address that the certificate does not cover to be left out")
	})
}
