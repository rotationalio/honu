package store

import (
	"bytes"
	"fmt"
	"slices"
	"time"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
)

// The peers of the network are stored in the replicas collection of the system database
// (SystemReplicas), a versioned metadata.Peer record for each, keyed by the ID that is
// derived from its PID. Deleting a peer writes a tombstone record, so that the deletion
// can replicate. The methods of this file are only valid on the system store, and
// return ErrNotSystem for any other store.

// Peers returns every peer that has not been deleted, in PID order.
func (s *Store) Peers() (peers []*metadata.Peer, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemReplicas[:])
	if bkt == nil {
		return nil, ErrNoPeers
	}

	// Most networks have only a few replicas, so this capacity usually holds all of them
	// with one allocation.
	peers = make([]*metadata.Peer, 0, 16)

	// Keys are sorted by peer ID then by version, so the versions of each peer are
	// contiguous and the latest version is the last one.
	var latest []byte
	emit := func() error {
		if latest == nil {
			return nil
		}

		peer := &metadata.Peer{}
		if err := object.UnmarshalSystem(object.Object(latest), peer); err != nil {
			return fmt.Errorf("could not decode peer: %w", err)
		}

		if !peer.IsTombstone() {
			peers = append(peers, peer)
		}
		return nil
	}

	var prefix []byte
	cursor := bkt.Cursor()
	for key, data := cursor.First(); key != nil; key, data = cursor.Next() {
		if data == nil || keys.Key(key).Check() != nil {
			continue
		}

		if prefix != nil && !bytes.HasPrefix(key, prefix) {
			if err = emit(); err != nil {
				return nil, err
			}
		}
		prefix, latest = keys.Key(key).ObjectPrefix(), data
	}

	if err = emit(); err != nil {
		return nil, err
	}

	// Do not return the allocated list, return nil instead if no peers.
	if len(peers) == 0 {
		return nil, nil
	}

	return slices.Clip(peers), nil
}

// RetrievePeer returns the latest version of the peer with the PID. ErrPeerNotFound is
// returned if the peer does not exist or has been deleted.
func (s *Store) RetrievePeer(pid uint32) (peer *metadata.Peer, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemReplicas[:])
	if bkt == nil {
		return nil, ErrNoPeers
	}

	if peer, err = latestPeerVersion(bkt, pid); err != nil {
		return nil, err
	}

	if peer == nil || peer.IsTombstone() {
		return nil, errors.ErrPeerNotFound
	}
	return peer, nil
}

// CreatePeer stores a new peer. The peer is validated (see metadata.Peer.Validate) and
// its addresses are replaced with their canonical forms; the store sets the version and
// the creation and modification times. A peer that was deleted is written as the next
// version after its tombstone.
//
// ErrPeerExists is returned if a peer with the PID exists, and ErrReadOnlyDB if the
// replica is read-only.
//
// NOTE: the peer is modified to hold the stored version.
func (s *Store) CreatePeer(peer *metadata.Peer) error {
	return s.writePeer(peer, func(prev *metadata.Peer) (*lamport.Scalar, error) {
		peer.Created = time.Time{}
		if prev == nil {
			return nil, nil
		}

		if !prev.IsTombstone() {
			return nil, errors.ErrPeerExists
		}
		return &prev.Version.Scalar, nil
	})
}

// UpdatePeer replaces the peer that has the PID with a new version, like CreatePeer,
// except that the time the peer was created is kept. ErrPeerNotFound is returned if the
// peer does not exist or has been deleted.
//
// NOTE: the peer is modified to hold the stored version.
func (s *Store) UpdatePeer(peer *metadata.Peer) error {
	return s.writePeer(peer, func(prev *metadata.Peer) (*lamport.Scalar, error) {
		if prev == nil || prev.IsTombstone() {
			return nil, errors.ErrPeerNotFound
		}

		peer.Created = prev.Created
		return &prev.Version.Scalar, nil
	})
}

// DeletePeer writes a tombstone for the peer with the PID, so that the deletion
// replicates. ErrPeerNotFound is returned if the peer does not exist or has been
// deleted, and ErrReadOnlyDB if the replica is read-only.
func (s *Store) DeletePeer(pid uint32) (err error) {
	if !s.system {
		return ErrNotSystem
	}

	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemReplicas[:])
	if bkt == nil {
		return ErrNoPeers
	}

	var peer *metadata.Peer
	if peer, err = latestPeerVersion(bkt, pid); err != nil {
		return err
	}

	if peer == nil || peer.IsTombstone() {
		return errors.ErrPeerNotFound
	}

	peer.Tombstone(s.pid, s.region)
	if err = putPeer(bkt, peer); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("could not delete peer %d: %w", pid, err)
	}
	return nil
}

// Validates the peer and writes it as a new version in one transaction. The parent
// function is called with the latest stored version of the peer, which is nil if there
// is none, and returns the version that the new one follows, or an error to write
// nothing. A Created time that parent leaves zero is set to the time of the write.
func (s *Store) writePeer(peer *metadata.Peer, parent func(*metadata.Peer) (*lamport.Scalar, error)) (err error) {
	if !s.system {
		return ErrNotSystem
	}

	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	if peer == nil {
		return errors.ValidationError(nil, errors.MissingField("peer"))
	}

	peer.Canonicalize()
	if err = peer.Validate(); err != nil {
		return err
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemReplicas[:])
	if bkt == nil {
		return ErrNoPeers
	}

	var prev *metadata.Peer
	if prev, err = latestPeerVersion(bkt, peer.PID); err != nil {
		return err
	}

	var scalar *lamport.Scalar
	if scalar, err = parent(prev); err != nil {
		return err
	}

	peer.Version = &metadata.Version{
		Scalar:  s.pid.Next(scalar),
		Region:  s.region,
		Parent:  scalar,
		Created: time.Now(),
	}
	peer.Modified = peer.Version.Created
	if peer.Created.IsZero() {
		peer.Created = peer.Version.Created
	}

	if err = putPeer(bkt, peer); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("could not store peer %d: %w", peer.PID, err)
	}
	return nil
}

// Returns the latest stored version of the peer with the PID, which may be a tombstone,
// or nil if no version of it is stored.
func latestPeerVersion(bkt *bbolt.Bucket, pid uint32) (peer *metadata.Peer, err error) {
	key, data := latestVersion(bkt, (&metadata.Peer{PID: pid}).ID())
	if key == nil {
		return nil, nil
	}

	peer = &metadata.Peer{}
	if err = object.UnmarshalSystem(object.Object(data), peer); err != nil {
		return nil, fmt.Errorf("could not decode peer %d: %w", pid, err)
	}
	return peer, nil
}

// Stores the peer as a version in the replicas bucket.
func putPeer(bkt *bbolt.Bucket, peer *metadata.Peer) (err error) {
	var data object.Object
	if data, err = object.MarshalSystem(peer); err != nil {
		return fmt.Errorf("could not marshal peer %d: %w", peer.PID, err)
	}

	if err = bkt.Put(keys.New(peer.ID(), &peer.Version.Scalar), data); err != nil {
		return fmt.Errorf("could not store peer %d: %w", peer.PID, err)
	}
	return nil
}
