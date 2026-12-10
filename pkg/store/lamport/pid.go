package lamport

// PID is the process ID of a replica, which makes it easy to create the next scalar
// version from a previous version. Each store holds its own PID, taken from its
// configuration, so that several replicas can run in one process.
type PID uint32

// Next returns the version that follows v for this process: the version ID is one more
// than the version ID of v (or 1 if v is nil) and the PID is this process ID.
func (p PID) Next(v *Scalar) Scalar {
	if v == nil {
		return Scalar{PID: uint32(p), VID: 1}
	}
	return Scalar{PID: uint32(p), VID: v.VID + 1}
}
