package metadata

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrUnknownCompressionAlgorithm = errors.New("unknown compression algorithm")
	ErrUnknownEncryptionAlgorithm  = errors.New("unknown encryption algorithm")
	ErrUnknownFieldType            = errors.New("unknown field type")
	ErrUnknownIndexType            = errors.New("unknown index type")
)
