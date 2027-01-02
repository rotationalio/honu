package store_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/x/region"
)

// Opens the system store of a replica with the PID at path, which is closed when the
// test ends.
func openSystemStore(t *testing.T, pid uint32, path string, readOnly bool) *store.Store {
	t.Helper()
	conf := &config.Config{PID: pid, Region: region.DEVELOPMENT, Store: config.StoreConfig{ReadOnly: readOnly}}
	db, err := store.OpenSystem(conf, path)
	require.NoError(t, err, "expected the system store to open")
	t.Cleanup(func() { db.Close() })
	return db
}

// Returns a valid peer with the PID.
func testPeer(pid uint32) *metadata.Peer {
	return &metadata.Peer{PID: pid, Name: "honu-a", Addresses: metadata.AddressList{"Honu-A"}, Region: region.LKE_US_EAST_1A}
}

// A peer is read back as it was written, including after the store is reopened.
func TestPeerPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "honu.db")
	db := openSystemStore(t, 8, path, false)

	peer := testPeer(12)
	require.NoError(t, db.CreatePeer(peer), "expected the peer to be created")
	require.Equal(t, metadata.AddressList{"honu-a:3264"}, peer.Addresses, "expected the addresses to be stored in their canonical form")
	require.EqualValues(t, 8, peer.Version.Scalar.PID, "expected the version to be stamped by the replica that wrote it")
	require.Equal(t, peer.Version.Created, peer.Created, "expected the store to set the created time")
	require.NoError(t, db.Close(), "expected the store to close")

	db = openSystemStore(t, 8, path, false)
	stored, err := db.RetrievePeer(12)
	require.NoError(t, err, "expected the peer to be read after a restart")
	require.Equal(t, peer.Addresses, stored.Addresses, "expected the addresses to be stored")
	require.Equal(t, peer.Name, stored.Name, "expected the name to be stored")
	require.Equal(t, peer.Version.Scalar, stored.Version.Scalar, "expected the version to be stored")
}

// Two replicas that add the same peer write the same object.
func TestPeerSameObject(t *testing.T) {
	for _, pid := range []uint32{8, 9} {
		db := openSystemStore(t, pid, filepath.Join(t.TempDir(), "honu.db"), false)
		peer := testPeer(12)
		require.NoError(t, db.CreatePeer(peer), "expected the peer to be created")

		err := db.DB().View(func(tx *bbolt.Tx) error {
			key := keys.New(testPeer(12).ID(), &peer.Version.Scalar)
			require.NotNil(t, tx.Bucket(store.SystemReplicas[:]).Get(key), "expected replica %d to store the peer under the ID of its PID", pid)
			return nil
		})
		require.NoError(t, err, "expected the replicas bucket to be read")
	}
}

func TestPeerLifecycle(t *testing.T) {
	db := openSystemStore(t, 8, filepath.Join(t.TempDir(), "honu.db"), false)

	peers, err := db.Peers()
	require.NoError(t, err, "expected the peers to be listed")
	require.Empty(t, peers, "expected a new replica to have no peers")

	for _, pid := range []uint32{300, 2, 12} {
		require.NoError(t, db.CreatePeer(testPeer(pid)), "expected peer %d to be created", pid)
	}
	require.ErrorIs(t, db.CreatePeer(testPeer(12)), errors.ErrPeerExists, "expected a PID to be used once")

	created, err := db.RetrievePeer(12)
	require.NoError(t, err, "expected the peer to be retrieved")

	update := testPeer(12)
	update.Name = "honu-b"
	require.NoError(t, db.UpdatePeer(update), "expected the peer to be updated")
	updated, err := db.RetrievePeer(12)
	require.NoError(t, err, "expected the updated peer to be retrieved")
	require.Equal(t, "honu-b", updated.Name, "expected the latest version to be returned")
	require.True(t, created.Created.Equal(updated.Created), "expected an update to keep the created time")
	require.True(t, updated.Modified.After(created.Modified), "expected an update to change the modified time")
	require.Equal(t, &created.Version.Scalar, updated.Version.Parent, "expected the update to follow the first version")

	peers, err = db.Peers()
	require.NoError(t, err, "expected the peers to be listed")
	require.Equal(t, []uint32{2, 12, 300}, peerPIDs(peers), "expected the latest version of each peer in PID order")

	require.NoError(t, db.DeletePeer(12), "expected the peer to be deleted")
	_, err = db.RetrievePeer(12)
	require.ErrorIs(t, err, errors.ErrPeerNotFound, "expected a deleted peer not to be found")
	require.ErrorIs(t, db.UpdatePeer(testPeer(12)), errors.ErrPeerNotFound, "expected a deleted peer not to be updated")
	require.ErrorIs(t, db.DeletePeer(12), errors.ErrPeerNotFound, "expected a deleted peer not to be deleted again")

	peers, err = db.Peers()
	require.NoError(t, err, "expected the peers to be listed")
	require.Equal(t, []uint32{2, 300}, peerPIDs(peers), "expected deleted peers not to be listed")

	again := testPeer(12)
	require.NoError(t, db.CreatePeer(again), "expected a deleted peer to be created again")
	require.EqualValues(t, 4, again.Version.Scalar.VID, "expected the new peer to follow the tombstone")
	require.True(t, again.Created.After(created.Created), "expected a peer that is created again to have a new created time")
}

func TestPeerErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "honu.db")
	db := openSystemStore(t, 8, path, false)

	var verrs errors.ValidationErrors
	require.ErrorAs(t, db.CreatePeer(&metadata.Peer{}), &verrs, "expected an invalid peer to be rejected")
	require.ErrorAs(t, db.UpdatePeer(&metadata.Peer{PID: 12, Addresses: metadata.AddressList{"http://honu"}}), &verrs, "expected an invalid update to be rejected")
	require.ErrorAs(t, db.CreatePeer(nil), &verrs, "expected a nil peer to be rejected")

	_, err := db.RetrievePeer(12)
	require.ErrorIs(t, err, errors.ErrPeerNotFound, "expected an unknown peer not to be found")
	require.ErrorIs(t, db.DeletePeer(12), errors.ErrPeerNotFound, "expected an unknown peer not to be deleted")
	require.NoError(t, db.Close(), "expected the store to close")

	readOnly := openSystemStore(t, 8, path, true)
	require.ErrorIs(t, readOnly.CreatePeer(testPeer(12)), errors.ErrReadOnlyDB, "expected a read-only replica not to create peers")
	require.ErrorIs(t, readOnly.UpdatePeer(testPeer(12)), errors.ErrReadOnlyDB, "expected a read-only replica not to update peers")
	require.ErrorIs(t, readOnly.DeletePeer(12), errors.ErrReadOnlyDB, "expected a read-only replica not to delete peers")

	other, err := store.Open(&config.Config{PID: 8, Region: region.DEVELOPMENT}, filepath.Join(t.TempDir(), "reef.db"))
	require.NoError(t, err, "expected a database store to open")
	defer other.Close()

	_, err = other.Peers()
	require.ErrorIs(t, err, store.ErrNotSystem, "expected peers to be refused on a database store")
	_, err = other.RetrievePeer(12)
	require.ErrorIs(t, err, store.ErrNotSystem, "expected peers to be refused on a database store")
	require.ErrorIs(t, other.CreatePeer(testPeer(12)), store.ErrNotSystem, "expected peers to be refused on a database store")
	require.ErrorIs(t, other.DeletePeer(12), store.ErrNotSystem, "expected peers to be refused on a database store")
}

// Returns the PIDs of the peers, in order.
func peerPIDs(peers []*metadata.Peer) []uint32 {
	listed := make([]uint32, 0, len(peers))
	for _, peer := range peers {
		listed = append(listed, peer.PID)
	}
	return listed
}

func TestRegisterPeer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "honu.db")
	db := openSystemStore(t, 8, path, false)

	local := testPeer(8)
	local.Addresses = nil
	require.NoError(t, db.RegisterPeer(local), "expected a replica without an address to register")
	require.EqualValues(t, 1, local.Version.Scalar.VID, "expected the first version")

	same := testPeer(8)
	same.Addresses = metadata.AddressList{}
	require.NoError(t, db.RegisterPeer(same), "expected an unchanged record to register")
	require.Equal(t, local.Version.Scalar, same.Version.Scalar, "expected the stored version without a new write")

	changed := testPeer(8)
	require.NoError(t, db.RegisterPeer(changed), "expected a changed record to register")
	require.EqualValues(t, 2, changed.Version.Scalar.VID, "expected a new version")
	require.True(t, local.Created.Equal(changed.Created), "expected the created time to be kept")

	require.ErrorIs(t, db.CreatePeer(testPeer(8)), errors.ErrLocalPeer, "expected the local record not to be created")
	require.ErrorIs(t, db.UpdatePeer(testPeer(8)), errors.ErrLocalPeer, "expected the local record not to be updated")
	require.ErrorIs(t, db.DeletePeer(8), errors.ErrLocalPeer, "expected the local record not to be deleted")
	require.NoError(t, db.Close(), "expected the store to close")

	// Another replica can delete the record, and the deletion can replicate.
	other := openSystemStore(t, 9, path, false)
	require.NoError(t, other.DeletePeer(8), "expected another replica to delete the record")
	require.NoError(t, other.Close(), "expected the store to close")

	db = openSystemStore(t, 8, path, false)
	again := testPeer(8)
	require.NoError(t, db.RegisterPeer(again), "expected a running replica to register after its record was deleted")
	require.EqualValues(t, 4, again.Version.Scalar.VID, "expected the record to follow the tombstone")

	require.ErrorIs(t, db.RegisterPeer(testPeer(9)), store.ErrNotLocal, "expected only the local replica to be registered")
	require.ErrorIs(t, db.RegisterPeer(nil), store.ErrNotLocal, "expected a nil peer to be rejected")
	require.NoError(t, db.Close(), "expected the store to close")

	readOnly := openSystemStore(t, 8, path, true)
	require.NoError(t, readOnly.RegisterPeer(testPeer(8)), "expected a read-only replica to skip registration")
}

func TestBootstrapPeers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "honu.db")
	db := openSystemStore(t, 8, path, false)
	listed := func(pid uint32, address string) *metadata.Peer {
		return &metadata.Peer{PID: pid, Addresses: metadata.AddressList{address}}
	}
	list := func() []*metadata.Peer {
		return []*metadata.Peer{listed(30, "c"), listed(8, "local"), listed(10, "listed"), listed(20, "deleted")}
	}

	require.NoError(t, db.CreatePeer(testPeer(10)), "expected a listed peer to be stored")
	require.NoError(t, db.CreatePeer(testPeer(20)), "expected a listed peer to be stored")
	require.NoError(t, db.DeletePeer(20), "expected a peer to be deleted")

	require.NoError(t, db.BootstrapPeers(list()), "expected the bootstrap list to be stored")
	peers, err := db.Peers()
	require.NoError(t, err, "expected the peers to be listed")
	require.Equal(t, []uint32{10, 30}, peerPIDs(peers), "expected the new peer, but not the local replica or a deleted peer")
	require.Equal(t, metadata.AddressList{"honu-a:3264"}, peers[0].Addresses, "expected a stored record not to be overwritten")
	require.Equal(t, metadata.AddressList{"c:3264"}, peers[1].Addresses, "expected the canonical address of the listed peer")
	require.Equal(t, lamport.Scalar{PID: 0, VID: 1}, peers[1].Version.Scalar, "expected a version that any replica's version supersedes")
	require.False(t, peers[1].Created.IsZero(), "expected the created time to be set")

	again := list()
	again[0] = listed(30, "moved")
	require.NoError(t, db.BootstrapPeers(again), "expected the bootstrap list to be stored again")
	stored, err := db.RetrievePeer(30)
	require.NoError(t, err, "expected the listed peer to be stored")
	require.Equal(t, peers[1], stored, "expected a stored record not to be written again")

	err = db.BootstrapPeers([]*metadata.Peer{listed(40, "d"), {PID: 50, Addresses: metadata.AddressList{"http://e"}}})
	require.Error(t, err, "expected a peer with an invalid address to be rejected")
	_, err = db.RetrievePeer(40)
	require.ErrorIs(t, err, errors.ErrPeerNotFound, "expected nothing to be stored from an invalid list")

	require.NoError(t, db.UpdatePeer(testPeer(30)), "expected a listed peer to be updated")
	require.NoError(t, db.Close(), "expected the store to close")

	readOnly := openSystemStore(t, 8, path, true)
	require.NoError(t, readOnly.BootstrapPeers([]*metadata.Peer{listed(60, "e")}), "expected a read-only replica to skip the list")
	_, err = readOnly.RetrievePeer(60)
	require.ErrorIs(t, err, errors.ErrPeerNotFound, "expected a read-only replica to store nothing")
}

func TestCandidates(t *testing.T) {
	db := openSystemStore(t, 8, filepath.Join(t.TempDir(), "honu.db"), false)

	candidates, err := db.Candidates()
	require.NoError(t, err, "expected the candidates to be listed")
	require.Empty(t, candidates, "expected no candidates when no peers are stored")

	require.NoError(t, db.RegisterPeer(testPeer(8)), "expected the local replica to be stored")
	require.NoError(t, db.CreatePeer(testPeer(10)), "expected a peer to be stored")
	require.NoError(t, db.CreatePeer(testPeer(20)), "expected a peer to be stored")
	require.NoError(t, db.DeletePeer(20), "expected a peer to be deleted")

	unreachable := testPeer(30)
	unreachable.Addresses = nil
	replica := openSystemStore(t, 30, filepath.Join(t.TempDir(), "honu.db"), false)
	require.NoError(t, replica.RegisterPeer(unreachable), "expected a replica without an address to register")

	candidates, err = db.Candidates()
	require.NoError(t, err, "expected the candidates to be listed")
	require.Equal(t, []uint32{10}, peerPIDs(candidates), "expected the stored peers without the local replica or a deleted peer")

	candidates, err = replica.Candidates()
	require.NoError(t, err, "expected the candidates to be listed")
	require.Empty(t, candidates, "expected a replica not to be its own candidate")
}
