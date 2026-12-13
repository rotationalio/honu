package golden

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrDuplicateVector = errors.New("golden vector names must be unique")
	ErrNoVectorName    = errors.New("golden vector must have a name")
	ErrTypeMismatch    = errors.New("golden vector value does not have the go type of its codec")
	ErrUnknownType     = errors.New("golden vector type has no codec")
)
