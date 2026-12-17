package client

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrNoDatabase            = errors.New("the dsn must name a database to access its collections, objects, and indexes")
	ErrUnsupportedFormat     = errors.New("the client can only send and receive application/honu+lani, application/msgpack, or application/json")
	ErrUnexpectedContentType = errors.New("the server replied with a content type that cannot be decoded into the reply")
	ErrInvalidDSN            = errors.New("the dsn must be formatted as honu://[username[:password]@]host[:port][/db][?tlsmode=mode]")
	ErrUnknownDriver         = errors.New("the dsn specifies a driver that the client does not support")
	ErrInvalidTLSMode        = errors.New("tlsmode must be one of disable, prefer, require, verify, or mutual")
	ErrTLSDisabled           = errors.New("TLS options cannot be used with tlsmode=disable")
	ErrMutualTLSCertificate  = errors.New("tlsmode=mutual requires a client certificate (see WithClientCertificate or WithCertificateChain)")
	ErrCertificateKeyPair    = errors.New("tlscert and tlskey must be set together")
	ErrCertificateConflict   = errors.New("tlschain cannot be combined with tlscert and tlskey")
	ErrNoCACertificates      = errors.New("the CA bundle has no PEM certificates")
	ErrInvalidTimeout        = errors.New("timeout must be a duration that is not negative, such as 30s")
	ErrClientTransport       = errors.New("transport and timeout options cannot be combined with WithClient")
	ErrTruncatedStream       = errors.New("the stream ended before its status frame")
	ErrUnknownFrame          = errors.New("the stream has a frame of an unknown kind")
	ErrTrailingFrames        = errors.New("the stream has data after its status frame")
	ErrStreamClosed          = errors.New("the stream is closed")
	ErrMissingObjectID       = errors.New("the metadata of the object must have the object ID to update it")
	ErrNotMsgpack            = errors.New("the document of the object is not application/msgpack")
	ErrTrailingData          = errors.New("the msgpack document has data after its value")
	ErrNotModified           = errors.New("the resource has not changed since the entity tag in IfNoneMatch")
	ErrInvalidETag           = errors.New("an entity tag must be * or a version in the form PID.VID, such as 8.12")
)
