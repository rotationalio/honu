package client

import (
	"context"
	"net/http"
	"strconv"

	"go.rtnl.ai/honu/pkg/metadata"
)

const peersEP = "/v1/peers"

// The peer methods are for an administrator to manage the replicas that the replica of
// the client knows of, which include itself. Peers are identified by their PID. Like the
// database methods, they work whether or not the DSN of the client names a database.
// The record of the replica itself is set by its configuration, so creating, updating,
// or deleting it returns a 409 *errors.StatusError.

// ListPeers returns every peer that has not been deleted, in PID order.
func (s *APIv1) ListPeers(ctx context.Context) (out []*metadata.Peer, err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, peersEP, nil, nil); err != nil {
		return nil, err
	}

	list := &frameList[metadata.Peer, *metadata.Peer]{}
	if _, err = s.Do(req, list, true); err != nil {
		return nil, err
	}
	return *list, nil
}

// CreatePeer adds the peer and returns it as the replica stored it, with its canonical
// addresses and first version. The error is a 409 *errors.StatusError if a peer with
// the PID exists, and a 400 if the peer is not valid.
func (s *APIv1) CreatePeer(ctx context.Context, in *metadata.Peer) (out *metadata.Peer, err error) {
	out = &metadata.Peer{}
	if err = s.Create(ctx, peersEP, in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// RetrievePeer returns the peer with the PID. The error is a 404 *errors.StatusError if
// the peer does not exist, and ErrNotModified if the IfNoneMatch option matches its
// ETag.
func (s *APIv1) RetrievePeer(ctx context.Context, pid uint32, opts ...RequestOption) (out *metadata.Peer, err error) {
	out = &metadata.Peer{}
	if err = s.Retrieve(ctx, peerPath(pid), out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdatePeer replaces the peer that has the PID of the argument, so a field that is not
// set is cleared, and returns its new version. The error is a 404 *errors.StatusError if
// the peer does not exist, and a 400 if the peer is not valid.
func (s *APIv1) UpdatePeer(ctx context.Context, in *metadata.Peer) (out *metadata.Peer, err error) {
	out = &metadata.Peer{}
	if err = s.Update(ctx, peerPath(in.PID), in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeletePeer deletes the peer with the PID. The error is a 404 *errors.StatusError if
// the peer does not exist.
func (s *APIv1) DeletePeer(ctx context.Context, pid uint32) error {
	return s.Delete(ctx, peerPath(pid))
}

// Returns the path of the peer with the PID.
func peerPath(pid uint32) string {
	return peersEP + "/" + strconv.FormatUint(uint64(pid), 10)
}
