package mime

import (
	"net/http"

	"go.rtnl.ai/honu/pkg/errors"
)

var (
	ErrUnknownMediaType    = errors.New("unknown mediatype")
	ErrUnknownMIME         = errors.New("unknown mimetype enum")
	ErrNotMsgPackDecodable = errors.New("destination does not implement msgp.Decodable")
	ErrNotLaniDecodable    = errors.New("destination does not implement lani.Decodable")
	ErrEmptyBody           = errors.Status(http.StatusBadRequest, "no data in request body")
	ErrBodyTooLarge        = errors.Status(http.StatusRequestEntityTooLarge, "maximum size limit exceeded")
	ErrLaniSingleFrame     = errors.Status(http.StatusBadRequest, "request body must contain a single lani frame")
)
