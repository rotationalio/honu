package config

import (
	"encoding/json"
	"io"
	"os"
	"strings"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/x/region"
)

// A peer of the bootstrap list, which has the fields that a replica is not able to set
// for another: the version and timestamps of a peer record are set when it is stored.
type bootstrapPeer struct {
	PID       uint32               `json:"pid"`
	Name      string               `json:"name"`
	Addresses metadata.AddressList `json:"addresses"`
	Cluster   string               `json:"cluster"`
	Network   string               `json:"network"`
	Region    region.Region        `json:"region"`
}

// GetName returns the name of the replica: Name, or the hostname of the machine if it
// is not set, or an empty string if the hostname cannot be determined.
func (c Config) GetName() string {
	if c.Name != "" {
		return c.Name
	}

	hostname, err := os.Hostname()
	if err != nil {
		return ""
	}
	return hostname
}

// GetAdvertiseAddr returns the configured addresses in their canonical form, in the
// order listed and without repeats (see metadata.Peer.Canonicalize). Spaces around an
// address are removed, so that the list can be written with spaces after its commas.
// An address that is not valid is returned as it is, for Validate to report.
func (c Config) GetAdvertiseAddr() []string {
	peer := &metadata.Peer{Addresses: make(metadata.AddressList, 0, len(c.AdvertiseAddr))}
	for _, address := range c.AdvertiseAddr {
		peer.Addresses = append(peer.Addresses, strings.TrimSpace(address))
	}

	peer.Canonicalize()
	if len(peer.Addresses) == 0 {
		return nil
	}
	return peer.Addresses
}

// LoadBootstrapPeers reads the peer bootstrap list from the file at BootstrapPeers,
// which lets a replica reach the network before it has synced. It returns nil if no
// file is configured. The file is a JSON array of peers, such as:
//
//	[{"pid": 1, "name": "honu-a", "addresses": ["honu-a.example.com:3264"], "region": "gcp-us-east-1b"}]
//
// Each peer needs a pid and at least one address; name, cluster, network, and region
// are optional. Addresses are returned in their canonical form, in the order listed
// (see metadata.Peer.Canonicalize). The list can include the replica that reads it, so
// that every replica can be given the same file.
//
// An error is returned if the file cannot be read, is not such a list, has a field that
// is not known (such as a misspelled one), has a peer that is not valid, or lists a PID
// twice.
func (c Config) LoadBootstrapPeers() (peers []*metadata.Peer, err error) {
	if c.BootstrapPeers == "" {
		return nil, nil
	}

	var f *os.File
	if f, err = os.Open(c.BootstrapPeers); err != nil {
		return nil, err
	}
	defer f.Close()

	decoder := json.NewDecoder(f)
	decoder.DisallowUnknownFields()

	var list []bootstrapPeer
	if err = decoder.Decode(&list); err != nil {
		return nil, errors.Fmt("could not parse the list of peers: %w", err)
	}

	if _, err = decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, ErrPeerListData
	}

	seen := make(map[uint32]struct{}, len(list))
	for i, entry := range list {
		peer := &metadata.Peer{
			PID:       entry.PID,
			Name:      entry.Name,
			Addresses: entry.Addresses,
			Cluster:   entry.Cluster,
			Network:   entry.Network,
			Region:    entry.Region,
		}

		peer.Canonicalize()
		if err = peer.Validate(); err != nil {
			return nil, errors.Fmt("peer at index %d: %w", i, err)
		}

		if _, ok := seen[peer.PID]; ok {
			return nil, errors.Fmt("peer at index %d: %w", i, ErrDuplicatePeer)
		}
		seen[peer.PID] = struct{}{}
		peers = append(peers, peer)
	}
	return peers, nil
}
