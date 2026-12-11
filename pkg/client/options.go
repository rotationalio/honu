package client

import (
	"net/http"

	"go.rtnl.ai/honu/pkg/mime"
)

// ClientOption allows us to configure the APIv1 client when it is created.
type ClientOption func(c *APIv1) error

func WithClient(client *http.Client) ClientOption {
	return func(c *APIv1) error {
		c.client = client
		return nil
	}
}

// WithFormat sets the format of request and reply bodies: mime.HONU (lani, the
// default), mime.MSGPACK, or mime.JSON. A value that cannot be encoded or decoded in the
// format, such as a collection in msgpack, is sent or received as JSON instead.
func WithFormat(format mime.MIME) ClientOption {
	return func(c *APIv1) error {
		switch format {
		case mime.HONU, mime.MSGPACK, mime.JSON:
			c.format = format
			return nil
		default:
			return ErrUnsupportedFormat
		}
	}
}
