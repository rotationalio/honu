package config_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/confire/contest"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/x/region"
)

// Writes a peer bootstrap list with the contents and returns its path.
func writePeers(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "peers.json")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0600), "could not write the bootstrap list")
	return path
}

func TestLoadBootstrapPeers(t *testing.T) {
	conf := config.Config{BootstrapPeers: writePeers(t, `[
		{"pid": 1, "name": "honu-a", "addresses": ["Honu-A", "10.0.1.5:8000"], "cluster": "reef-cluster", "network": "reef-vpc", "region": "gcp-us-east-1b"},
		{"pid": 2, "addresses": ["honu-b:3264"]}
	]`)}

	peers, err := conf.LoadBootstrapPeers()
	require.NoError(t, err, "expected the list to load")
	require.Equal(t, []*metadata.Peer{
		{PID: 1, Name: "honu-a", Addresses: metadata.AddressList{"honu-a:3264", "10.0.1.5:8000"}, Cluster: "reef-cluster", Network: "reef-vpc", Region: region.GCP_US_EAST_1B},
		{PID: 2, Addresses: metadata.AddressList{"honu-b:3264"}},
	}, peers, "expected every peer with canonical addresses in the order listed")

	t.Run("NotConfigured", func(t *testing.T) {
		peers, err := config.Config{}.LoadBootstrapPeers()
		require.NoError(t, err, "expected no error without a list")
		require.Empty(t, peers, "expected no peers without a list")
	})

	t.Run("Empty", func(t *testing.T) {
		peers, err := config.Config{BootstrapPeers: writePeers(t, "[]\n")}.LoadBootstrapPeers()
		require.NoError(t, err, "expected an empty list to be valid")
		require.Empty(t, peers, "expected no peers from an empty list")
	})

	t.Run("Missing", func(t *testing.T) {
		_, err := config.Config{BootstrapPeers: filepath.Join(t.TempDir(), "peers.json")}.LoadBootstrapPeers()
		require.ErrorIs(t, err, fs.ErrNotExist, "expected a missing file to be reported")
	})
}

func TestUnreadableBootstrapPeers(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		issue    string
	}{
		{"empty file", "", "could not parse"},
		{"not a list", `{"pid": 1}`, "could not parse"},
		{"unknown field", `[{"pid": 1, "address": "honu"}]`, `unknown field "address"`},
		{"unknown region", `[{"pid": 1, "addresses": ["honu"], "region": "mars"}]`, "could not parse"},
		{"trailing data", `[] []`, "unexpected data"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			peers, err := config.Config{BootstrapPeers: writePeers(t, tc.contents)}.LoadBootstrapPeers()
			require.ErrorContains(t, err, tc.issue, "expected the list not to be read")
			require.Nil(t, peers, "expected no peers from a list that cannot be read")

			var invalid errors.ValidationErrors
			require.False(t, errors.As(err, &invalid), "expected an error that is not about particular peers")
		})
	}
}

func TestInvalidBootstrapPeers(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		valid    []uint32
		fields   []string
	}{
		{"no pid", `[{"addresses": ["honu"]}, {"pid": 2, "addresses": ["reef"]}]`, []uint32{2}, []string{"peers[0].pid"}},
		{"no addresses", `[{"pid": 1, "addresses": ["honu"]}, {"pid": 2}]`, []uint32{1}, []string{"peers[1].addresses"}},
		{"invalid address", `[{"pid": 1, "addresses": ["honu", "http://honu"]}]`, nil, []string{"peers[0].addresses[1]"}},
		{"null peer", `[{"pid": 1, "addresses": ["honu"]}, null]`, []uint32{1}, []string{"peers[1].pid", "peers[1].addresses"}},
		{"repeated pid", `[{"pid": 1, "addresses": ["honu"]}, {"pid": 1, "addresses": ["reef"]}]`, []uint32{1}, []string{"peers[1].pid"}},
		{"pid of a skipped peer", `[{"pid": 1}, {"pid": 1, "addresses": ["reef"]}]`, []uint32{1}, []string{"peers[0].addresses"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			peers, err := config.Config{BootstrapPeers: writePeers(t, tc.contents)}.LoadBootstrapPeers()

			var invalid errors.ValidationErrors
			require.ErrorAs(t, err, &invalid, "expected the invalid peers to be reported")

			var fields []string
			for _, field := range invalid {
				fields = append(fields, field.Field)
			}
			require.Equal(t, tc.fields, fields, "expected each problem to name the index of its peer")

			var valid []uint32
			for _, peer := range peers {
				valid = append(valid, peer.PID)
			}
			require.Equal(t, tc.valid, valid, "expected only the valid peers to be returned")
		})
	}
}

// The advertised addresses and the bootstrap list are checked with the configuration,
// so that a replica does not start with either of them wrong.
func TestPeerConfig(t *testing.T) {
	t.Run("AddressList", func(t *testing.T) {
		setTestEnv(t)
		t.Cleanup(contest.Env{"HONU_ADVERTISE_ADDR": "honu-a.example.com, 10.0.1.5:8000"}.Set())

		conf, err := config.New()
		require.NoError(t, err, "expected a list of addresses with spaces to be valid")
		require.Equal(t, []string{"honu-a.example.com:3264", "10.0.1.5:8000"}, conf.GetAdvertiseAddr(), "expected both addresses in their canonical form")
		require.Nil(t, config.Config{}.GetAdvertiseAddr(), "expected no addresses when none are configured")
	})

	t.Run("InvalidAddress", func(t *testing.T) {
		setTestEnv(t)
		t.Cleanup(contest.Env{"HONU_ADVERTISE_ADDR": "honu-a,http://honu-b"}.Set())

		_, err := config.New()
		require.ErrorIs(t, err, errors.ErrInvalidAddress, "expected an invalid address to be rejected")
		require.ElementsMatch(t, []string{"advertiseAddr"}, invalidFields(t, err), "expected the setting to be named")
	})

	t.Run("InvalidPeer", func(t *testing.T) {
		setTestEnv(t)
		t.Cleanup(contest.Env{"HONU_BOOTSTRAP_PEERS": writePeers(t, `[{"pid": 1}]`)}.Set())

		_, err := config.New()
		require.NoError(t, err, "expected an invalid peer not to stop the replica")
	})

	t.Run("UnreadableList", func(t *testing.T) {
		setTestEnv(t)
		t.Cleanup(contest.Env{"HONU_BOOTSTRAP_PEERS": writePeers(t, `{"pid": 1}`)}.Set())

		_, err := config.New()
		require.ErrorContains(t, err, "could not parse", "expected an unreadable bootstrap list to be rejected")
		require.ElementsMatch(t, []string{"bootstrapPeers"}, invalidFields(t, err), "expected the setting to be named")
	})
}

func TestGetName(t *testing.T) {
	require.Equal(t, "honu-a", config.Config{Name: "honu-a"}.GetName(), "expected the configured name")

	hostname, err := os.Hostname()
	require.NoError(t, err, "could not get the hostname")
	require.Equal(t, hostname, config.Config{}.GetName(), "expected the hostname without a name")
}
