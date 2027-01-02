package keys

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrInvalidFloat = errors.New("NaN cannot be indexed")
	ErrTimeRange    = errors.New("time cannot be indexed outside of the range of int64 unix nanoseconds")
)
