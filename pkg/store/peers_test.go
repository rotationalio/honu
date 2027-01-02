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
	require.ErrorAs(t, db.UpdatePeer(&metadata.Peer{PID: 12}), &verrs, "expected an invalid update to be rejected")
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
