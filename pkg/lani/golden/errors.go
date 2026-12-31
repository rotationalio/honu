package golden

import "go.rtnl.ai/honu/pkg/errors"

var (
	ErrDataAfterStatus  = errors.New("object stream has data after its status frame")
	ErrDuplicateVector  = errors.New("golden vector names must be unique")
	ErrFileCount        = errors.New("golden archive must have one file for each vector")
	ErrNoStreamStatus   = errors.New("object stream must end with a status frame")
	ErrNoVectorName     = errors.New("golden vector must have a name")
	ErrTypeMismatch     = errors.New("golden vector value does not have the go type of its codec")
	ErrUnknownFrameKind = errors.New("object stream frame has an unknown kind")
	ErrUnknownType      = errors.New("golden vector type has no codec")
)
