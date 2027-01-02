package server

import (
	"net/http"
	"strconv"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
)

// The peer routes are for an administrator to manage the replicas that the local replica
// knows of, which include the local replica. Replicas do not use them to talk to one
// another. Like every route outside of a database, they need the management token.

// ListPeers writes every peer that has not been deleted, in PID order: a JSON array, or
// a stream of lani frames.
func (s *Server) ListPeers(w http.ResponseWriter, r *http.Request) (err error) {
	var peers []*metadata.Peer
	if peers, err = s.dbs.System().Peers(); err != nil {
		return err
	}

	// An empty list is rendered as an empty JSON array rather than null.
	if peers == nil {
		peers = make([]*metadata.Peer, 0)
	}
	return render.Negotiate(r).Render(http.StatusOK, w, render.Frames[*metadata.Peer](peers))
}

// CreatePeer adds the peer in the request body. The replica sets the version and
// timestamps. The reply is 201 with the peer and its ETag, 409 if a peer with the PID
// exists or the PID is that of the local replica, and 400 if the peer is not valid.
func (s *Server) CreatePeer(w http.ResponseWriter, r *http.Request) (err error) {
	peer := &metadata.Peer{}
	if err = mime.Bind(w, r, peer); err != nil {
		return err
	}

	if err = s.dbs.System().CreatePeer(peer); err != nil {
		return err
	}

	setPeerHeaders(w.Header(), peer)
	return render.Negotiate(r).Render(http.StatusCreated, w, peer)
}

// RetrievePeer writes the peer with the PID in the path with its ETag, or 304 with no
// body if If-None-Match matches the ETag. The reply is 404 if the peer does not exist or
// has been deleted.
func (s *Server) RetrievePeer(w http.ResponseWriter, r *http.Request) (err error) {
	var pid uint32
	if pid, err = parsePID(r); err != nil {
		return err
	}

	var peer *metadata.Peer
	if peer, err = s.dbs.System().RetrievePeer(pid); err != nil {
		return err
	}

	setPeerHeaders(w.Header(), peer)
	if notModified(w, r) {
		return nil
	}
	return render.Negotiate(r).Render(http.StatusOK, w, peer)
}

// UpdatePeer replaces the peer with the PID in the path with the one in the request
// body, so a field left out of the body is cleared. The body may leave out the PID, but
// cannot name another one. The reply is 200 with the peer and its ETag, 404 if the peer
// does not exist or has been deleted, 409 for the local replica, whose record is set by
// its configuration, and 400 if the peer is not valid.
func (s *Server) UpdatePeer(w http.ResponseWriter, r *http.Request) (err error) {
	var pid uint32
	if pid, err = parsePID(r); err != nil {
		return err
	}

	peer := &metadata.Peer{}
	if err = mime.Bind(w, r, peer); err != nil {
		return err
	}

	if peer.PID != 0 && peer.PID != pid {
		return errors.ErrIDMismatch
	}
	peer.PID = pid

	if err = s.dbs.System().UpdatePeer(peer); err != nil {
		return err
	}

	setPeerHeaders(w.Header(), peer)
	return render.Negotiate(r).Render(http.StatusOK, w, peer)
}

// DeletePeer deletes the peer with the PID in the path. The reply is 204 with no body,
// 404 if the peer does not exist or has been deleted, or 409 for the local replica.
func (s *Server) DeletePeer(w http.ResponseWriter, r *http.Request) (err error) {
	var pid uint32
	if pid, err = parsePID(r); err != nil {
		return err
	}

	if err = s.dbs.System().DeletePeer(pid); err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Returns the PID in the path of the request. A value that cannot be the PID of a peer,
// which includes 0, is not found.
func parsePID(r *http.Request) (uint32, error) {
	pid, err := strconv.ParseUint(r.PathValue("pid"), 10, 32)
	if err != nil || pid == 0 {
		return 0, errors.ErrPeerNotFound
	}
	return uint32(pid), nil
}

// Sets the ETag of the peer, the version of its record.
func setPeerHeaders(header http.Header, peer *metadata.Peer) {
	if peer.Version != nil {
		header.Set(headerETag, peer.Version.Scalar.ETag())
	}
}
