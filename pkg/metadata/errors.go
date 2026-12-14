package metadata

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrUnknownEncryptionAlgorithm = errors.New("unknown encryption algorithm")
	ErrUnknownFieldType           = errors.New("unknown field type")
	ErrUnknownIndexType           = errors.New("unknown index type")
)
