package client_test

import (
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/x/region"
)

// Returns the PIDs of the peers.
func peerPIDs(peers []*metadata.Peer) []uint32 {
	listed := make([]uint32, 0, len(peers))
	for _, peer := range peers {
		listed = append(listed, peer.PID)
	}
	return listed
}

// A peer is created, listed, retrieved, updated, and deleted by its PID, and the record
// of the server itself cannot be changed.
func (s *clientSuite) TestPeers() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		list, err := cli.ListPeers(ctx)
		require.NoError(err, "could not list the peers")
		require.Equal([]uint32{honutest.PID}, peerPIDs(list), "expected only the server itself")

		created, err := cli.CreatePeer(ctx, &metadata.Peer{PID: 12, Name: "honu-b", Addresses: metadata.AddressList{"Honu-B"}, Region: region.LKE_US_EAST_1A})
		require.NoError(err, "could not create a peer")
		require.Equal(metadata.AddressList{"honu-b:3264"}, created.Addresses, "expected the canonical address")
		require.NotNil(created.Version, "expected the created peer to have a version")

		retrieved, err := cli.RetrievePeer(ctx, 12)
		require.NoError(err, "could not retrieve the peer")
		require.True(created.Equals(retrieved), "expected the created peer to be retrieved")

		_, err = cli.RetrievePeer(ctx, 12, client.IfNoneMatch(created.Version.Scalar))
		require.ErrorIs(err, client.ErrNotModified, "expected the current version not to be sent again")

		retrieved.Name = "honu-c"
		updated, err := cli.UpdatePeer(ctx, retrieved)
		require.NoError(err, "could not update the peer")
		require.Equal("honu-c", updated.Name, "expected the new name")
		require.NotEqual(created.Version.Scalar, updated.Version.Scalar, "expected a new version")

		list, err = cli.ListPeers(ctx)
		require.NoError(err, "could not list the peers")
		require.Equal([]uint32{honutest.PID, 12}, peerPIDs(list), "expected the peers in PID order")

		_, err = cli.CreatePeer(ctx, &metadata.Peer{PID: 12})
		requireStatusError(s.T(), err, errors.ErrPeerExists)

		_, err = cli.CreatePeer(ctx, &metadata.Peer{})
		serr := &errors.StatusError{}
		require.True(errors.As(err, &serr), "expected an invalid peer to fail with a status error")
		require.Len(serr.Fields, 1, "expected the invalid field to be reported")
		require.Equal("pid", serr.Fields[0].Field, "expected the PID to be named")

		_, err = cli.UpdatePeer(ctx, &metadata.Peer{PID: honutest.PID})
		requireStatusError(s.T(), err, errors.ErrLocalPeer)
		requireStatusError(s.T(), cli.DeletePeer(ctx, honutest.PID), errors.ErrLocalPeer)

		require.NoError(cli.DeletePeer(ctx, 12), "could not delete the peer")
		_, err = cli.RetrievePeer(ctx, 12)
		requireStatusError(s.T(), err, errors.ErrPeerNotFound)
		requireStatusError(s.T(), cli.DeletePeer(ctx, 12), errors.ErrPeerNotFound)
	})
}
