package client

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrUnsupportedFormat     = errors.New("the client can only send and receive application/honu+lani, application/msgpack, or application/json")
	ErrUnexpectedContentType = errors.New("the server replied with a content type that cannot be decoded into the reply")
)
