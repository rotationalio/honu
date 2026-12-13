package metadata

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrUnknownFieldType = errors.New("unknown field type")
	ErrUnknownIndexType = errors.New("unknown index type")
)
