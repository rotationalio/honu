package server

import (
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"

	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
)

// Returns the addresses that other replicas are told to connect to the local replica on,
// where listen is the address that the server is listening on.
//
// The configured addresses are used if there are any. Otherwise they are discovered:
// if the server listens on every interface, they are the IP addresses of the network
// interfaces and the hostname, and if it listens on one IP address, only that address.
// With TLS, an address that the certificate of the replica does not cover is left out,
// since no replica could connect to it. The list may be empty, which is logged.
func (s *Server) advertisedAddresses(listen *net.TCPAddr) metadata.AddressList {
	addresses := metadata.AddressList(s.conf.GetAdvertiseAddr())
	if len(addresses) == 0 {
		hostname, err := os.Hostname()
		if err != nil {
			logger.Warn("could not determine the hostname to advertise", logger.Err(err))
		}

		var ips []netip.Addr
		if ips, err = interfaceAddresses(); err != nil {
			logger.Warn("could not read the network interfaces to advertise", logger.Err(err))
		}
		addresses = discoverAddresses(listen.AddrPort(), hostname, ips)
	}

	if leaf := s.certificate(); leaf != nil {
		var uncovered metadata.AddressList
		if addresses, uncovered = certifiedAddresses(leaf, addresses); len(uncovered) > 0 {
			logger.Warn("addresses that the TLS certificate does not cover are not advertised", slog.Any("addresses", uncovered))
		}
	}

	if len(addresses) == 0 {
		logger.Warn("the local replica has no address to advertise, so other replicas cannot connect to it")
	}
	return addresses
}

// Returns the leaf certificate that the server presents, or nil without TLS.
func (s *Server) certificate() *x509.Certificate {
	if s.srv.TLSConfig == nil {
		return nil
	}
	return s.srv.TLSConfig.Certificates[0].Leaf
}

// Returns the addresses to advertise for a server that listens on the address, given
// the hostname and the IP addresses of the network interfaces of the machine. Every
// address has the port that is listened on. Loopback and link-local addresses are left
// out, since other machines cannot connect to them.
//
// The addresses are ordered with the most local first: private IP addresses, then the
// other IP addresses, then the hostname.
func discoverAddresses(listen netip.AddrPort, hostname string, ips []netip.Addr) metadata.AddressList {
	// A server that listens on one address cannot be reached on the others.
	if bound := listen.Addr().Unmap(); bound.IsValid() && !bound.IsUnspecified() {
		ips, hostname = []netip.Addr{bound}, ""
	}

	ips = slices.DeleteFunc(slices.Clone(ips), func(ip netip.Addr) bool { return !reachable(ip) })
	slices.SortStableFunc(ips, func(a, b netip.Addr) int {
		switch {
		case a.IsPrivate() == b.IsPrivate():
			return 0
		case a.IsPrivate():
			return -1
		default:
			return 1
		}
	})

	port := strconv.Itoa(int(listen.Port()))
	peer := &metadata.Peer{}
	for _, ip := range ips {
		peer.Addresses = append(peer.Addresses, net.JoinHostPort(ip.String(), port))
	}

	if hostname != "" {
		address, err := metadata.CanonicalAddress(net.JoinHostPort(hostname, port))
		if host, _, serr := net.SplitHostPort(address); err == nil && serr == nil && host != "localhost" {
			peer.Addresses = append(peer.Addresses, address)
		}
	}

	peer.Canonicalize()
	return peer.Addresses
}

// Returns the IP addresses of the network interfaces that are up, without loopback and
// link-local addresses.
func interfaceAddresses() (ips []netip.Addr, err error) {
	var interfaces []net.Interface
	if interfaces, err = net.Interfaces(); err != nil {
		return nil, err
	}

	for _, device := range interfaces {
		if device.Flags&net.FlagUp == 0 {
			continue
		}

		var addrs []net.Addr
		if addrs, err = device.Addrs(); err != nil {
			return nil, err
		}

		for _, addr := range addrs {
			network, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}

			if ip, ok := netip.AddrFromSlice(network.IP); ok && reachable(ip.Unmap()) {
				ips = append(ips, ip.Unmap())
			}
		}
	}
	return ips, nil
}

// Reports whether another machine could connect to the IP address.
func reachable(ip netip.Addr) bool {
	return ip.IsValid() && !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast() && !ip.IsLinkLocalUnicast()
}

// Splits the addresses into those that the certificate covers, so that a replica that
// connects to one can verify it, and those that it does not.
func certifiedAddresses(leaf *x509.Certificate, addresses metadata.AddressList) (covered, uncovered metadata.AddressList) {
	for _, address := range addresses {
		host, _, err := net.SplitHostPort(address)
		if err == nil && leaf.VerifyHostname(host) == nil {
			covered = append(covered, address)
		} else {
			uncovered = append(uncovered, address)
		}
	}
	return covered, uncovered
}

// Writes the record of the local replica to the peers, so that remote replicas learn how
// to connect to it, where listen is the address that the server is listening on. The
// record is only written if it changed (see store.Store.RegisterPeer).
func (s *Server) register(listen net.Addr) error {
	tcp, ok := listen.(*net.TCPAddr)
	if !ok {
		return fmt.Errorf("cannot advertise the listener address %s", listen)
	}

	return s.dbs.System().RegisterPeer(&metadata.Peer{
		PID:       s.conf.PID,
		Name:      s.conf.GetName(),
		Addresses: s.advertisedAddresses(tcp),
		Cluster:   s.conf.Cluster,
		Network:   s.conf.Network,
		Region:    s.conf.Region,
	})
}

// Returns the peers that the local replica can choose to connect to, as stored in the system
// database (see store.Store.Candidates).
//
// TODO: this will also have to collect local peer information for the anti-entropy
// bandit selection and info about what is the best address to connect on.
func (s *Server) candidates() ([]*metadata.Peer, error) {
	return s.dbs.System().Candidates()
}
