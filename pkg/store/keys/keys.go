package keys

import (
	"bytes"
	"encoding/binary"
	"errors"

	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

const (
	// The default size of a v1 object storage key.
	keySize int = 29

	// The version of the key for compatibility indication; increment this number any time
	// the underlying key data is no longer compatible with the previous version.
	keyVersion byte = 0x1
)

var (
	ErrBadVersion = errors.New("key is malformed: cannot decode specified version")
	ErrBadSize    = errors.New("key is malformed: incorrect size")
	ErrMalformed  = errors.New("key is malformed: cannot parse version components")
)

// Keys are used to store objects in the underlying key/value store. A key is 29 bytes
// long and is composed of a 16 byte object ID, the lamport scalar version of the object
// as an 8 byte uint64 version ID and a 4 byte uint32 process ID, and a final byte that
// indicates the key version and marshaling compatibility. There are no separator
// characters between the components of the key since all components are a fixed length.
//
// A key is structured as oid::vid::pid::keyVersion
//
// The object ID comes first so that every version of an object shares the raw object
// ID as its prefix and the versions of an object are contiguous in the store. The key
// version comes last so that it can be checked by reading the final byte of the key.
//
// Note that the version is serialized differently than the lamport scalar in order to
// maintain lexicographic sorting of the the data.
type Key []byte

// Create a new key for the specified object ID with the given version. If the version
// is nil, the version bytes are zero and the key can be used to look up the object by
// its prefix; either the latest version of the object or all versions of the object.
func New(oid ulid.ULID, vers *lamport.Scalar) Key {
	key := make([]byte, keySize)
	copy(key[0:16], oid[:])
	if vers != nil {
		binary.BigEndian.PutUint64(key[16:24], vers.VID)
		binary.BigEndian.PutUint32(key[24:28], vers.PID)
	}
	key[28] = keyVersion
	return Key(key)
}

// Returns the object ID encoded in the key as a ulid.
func (k Key) ObjectID() ulid.ULID {
	if err := k.Check(); err != nil {
		panic(err)
	}
	return ulid.ULID(k[0:16])
}

// Returns the version specified by the key if any (if no version is specified then
// returns a zero valued version rather than nil).
func (k Key) Version() lamport.Scalar {
	if err := k.Check(); err != nil {
		panic(err)
	}
	return lamport.Scalar{
		VID: binary.BigEndian.Uint64(k[16:24]),
		PID: binary.BigEndian.Uint32(k[24:28]),
	}
}

// ObjectPrefix returns the object ID without any version information; every version
// of the object has this prefix.
func (k Key) ObjectPrefix() []byte {
	if err := k.Check(); err != nil {
		panic(err)
	}
	return k[0:16]
}

// ObjectLimit returns the object ID incremented by one, which is the smallest prefix
// that sorts after every version of the object. This can be used to create a range
// query for all versions of an object where the start is the ObjectPrefix. If the
// object ID is all 0xff bytes there is no such prefix and nil is returned, meaning
// that the range has no upper limit.
func (k Key) ObjectLimit() []byte {
	if err := k.Check(); err != nil {
		panic(err)
	}

	limit := make([]byte, 16)
	copy(limit, k[0:16])

	// Increment the object ID as a big-endian number, carrying into the previous byte
	// when a byte overflows.
	for i := len(limit) - 1; i >= 0; i-- {
		limit[i]++
		if limit[i] != 0 {
			return limit
		}
	}
	return nil
}

// HasVersion checks if there is any version information or if only the object prefix
// is specified by the key. If false, then the Version() method is guaranteed to return
// a zero valued version. If true, then there is a specific version described by the key.
func (k Key) HasVersion() bool {
	if err := k.Check(); err != nil {
		panic(err)
	}

	for i := 16; i < 28; i++ {
		if k[i] != 0 {
			return true
		}
	}
	return false
}

// Check that the key is the correct size and that its final byte is the key version.
func (k Key) Check() error {
	if len(k) != keySize {
		return ErrBadSize
	}

	if k[keySize-1] != keyVersion {
		return ErrBadVersion
	}

	return nil
}

//===========================================================================
// Sort Interface
//===========================================================================

type Keys []Key

func (k Keys) Len() int           { return len(k) }
func (k Keys) Less(i, j int) bool { return bytes.Compare(k[i][:], k[j][:]) < 0 }
func (k Keys) Swap(i, j int)      { k[i], k[j] = k[j], k[i] }
