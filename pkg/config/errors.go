package config

import "go.rtnl.ai/honu/pkg/errors"

var (
	// ErrDuplicatePeer is returned when the peer bootstrap list has a PID twice.
	ErrDuplicatePeer = errors.New("the PID is listed more than once")

	// ErrPeerListData is returned when the peer bootstrap list is followed by data.
	ErrPeerListData = errors.New("unexpected data after the list of peers")
)
