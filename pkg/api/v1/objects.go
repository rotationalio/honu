package api

import "go.rtnl.ai/honu/pkg/lani"

//go:generate msgp

var (
	_ lani.Encodable = (*RestoreRequest)(nil)
	_ lani.Decodable = (*RestoreRequest)(nil)
)

//===========================================================================
// Restore Request
//===========================================================================

// RestoreRequest is the body of a request to restore an earlier version of an object.
// The version is formatted as PID.VID (e.g. 8.12), the same as the ETag of the object.
type RestoreRequest struct {
	Version string `json:"version" msg:"version"`
}

// Size returns the number of bytes that Encode writes for the restore request.
func (r *RestoreRequest) Size() int {
	return sizeString(r.Version)
}

// Encode the restore request as its version string.
func (r *RestoreRequest) Encode(e *lani.Encoder) (n int, err error) {
	return e.EncodeString(r.Version)
}

// Decode the restore request in the order that Encode writes it.
func (r *RestoreRequest) Decode(d *lani.Decoder) (err error) {
	r.Version, err = d.DecodeString()
	return err
}
