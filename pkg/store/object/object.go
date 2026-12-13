package object

import (
	"encoding/binary"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

// A compatibility indicator, increment this number any time the underlying storage is
// no longer compatible with the previous storage version and needs a different type of
// deserialization mechanism.
const StorageVersion uint8 = 1

// An object is the serial data that's written to the underlying storage and is composed
// of a one byte version indicator, the length of the document data, the document data,
// and the metadata serialized in a format that can be easily unmarshaled and marshaled
// without requiring copying of data into multiple byte slices.
type Object []byte

// ParseID parses an object ID from a client (e.g. in a request path or header). Object
// IDs are always ULIDs: a client that supplies its own 16 byte ID, such as a UUID,
// sends it as a ULID string. ErrInvalidObjectID, a 400 status error, is returned if
// the ID cannot be parsed or is zero.
func ParseID(value string) (id ulid.ULID, err error) {
	if id, err = ulid.Parse(value); err != nil || id.IsZero() {
		return ulid.Zero, errors.ErrInvalidObjectID
	}
	return id, nil
}

// Create an object for storage by writing the metadata and the data into a new byte
// slice ready for storage on disk.
func Marshal(meta *metadata.Metadata, data []byte) (_ Object, err error) {
	// Create an encoder of the correct size that requires no allocations: the storage
	// version byte, the length prefixed data, then the not nil bool and the metadata.
	encoder := lani.Encoder{}
	encoder.Grow(1 + lani.SizeUvarint(uint64(len(data))) + len(data) + 1 + meta.Size())

	// Write the storage version to the encoder
	if _, err = encoder.EncodeUint8(StorageVersion); err != nil {
		return nil, err
	}

	// Write the bytes to the encoder
	if _, err = encoder.Encode(data); err != nil {
		return nil, err
	}

	// Append the metadata to the encoder
	if _, err = encoder.EncodeStruct(meta); err != nil {
		return nil, err
	}

	return Object(encoder.Bytes()), nil
}

func (o Object) StorageVersion() uint8 {
	if len(o) == 0 {
		return 0
	}
	return uint8(o[0])
}

// Shortcut for parsing the metadata then getting the key from it. However, it is not
// recommended to do this if you need access to the metadata since that will require
// parsing the metadata twice.
func (o Object) Key() (_ keys.Key, err error) {
	// TODO: parse the key from the metadata without parsing the entire struct.
	var meta *metadata.Metadata
	if meta, err = o.Metadata(); err != nil {
		return nil, err
	}
	return meta.Key(), nil
}

func (o Object) Metadata() (*metadata.Metadata, error) {
	if o.StorageVersion() != StorageVersion {
		return nil, ErrBadVersion
	}

	d, b := o.dataLength()
	if d < 0 {
		return nil, ErrMalformed
	}

	meta := &metadata.Metadata{}
	decoder := lani.NewDecoder(o[1+d+b:])
	if _, err := decoder.DecodeStruct(meta); err != nil {
		return nil, err
	}

	return meta, nil
}

func (o Object) Data() ([]byte, error) {
	if o.StorageVersion() != StorageVersion {
		return nil, ErrBadVersion
	}

	d, b := o.dataLength()
	switch {
	case d < 0:
		return nil, ErrMalformed
	case d == 0:
		return nil, nil
	default:
		return o[1+b : 1+b+d], nil
	}
}

// WithoutData returns a copy of the object with the same metadata and an empty
// document, such as to send the metadata of objects without their documents. The
// metadata is copied as it is stored, without being decoded. ErrBadVersion or
// ErrMalformed is returned if the object cannot be read.
func (o Object) WithoutData() (_ Object, err error) {
	if o.StorageVersion() != StorageVersion {
		return nil, ErrBadVersion
	}

	var d, b int
	if d, b = o.dataLength(); d < 0 {
		return nil, ErrMalformed
	}

	// The storage version, a zero length document (a one byte uvarint), and the
	// metadata that followed the document.
	meta := o[1+b+d:]
	empty := make(Object, 0, 2+len(meta))
	empty = append(empty, StorageVersion, 0x00)
	return append(empty, meta...), nil
}

// If true the object is a tombstone meaning that the object was deleted at this
// version. The tombstone flag is read from the version metadata rather than inferred
// from the data, so an object that stores an empty document is not a tombstone. An
// object that cannot be decoded or that has no version is not a tombstone.
func (o Object) Tombstone() bool {
	vers, err := o.version()
	if err != nil || vers == nil {
		return false
	}
	return vers.Tombstone
}

// If true the object is a destroy marker: a tombstone written when the version history
// of the object was destroyed. Like Tombstone, only the version metadata is decoded,
// and an object that cannot be decoded or that has no version is not a destroy marker.
func (o Object) Destroyed() bool {
	vers, err := o.version()
	if err != nil || vers == nil {
		return false
	}
	return vers.Tombstone && vers.Destroyed
}

// Decodes only the version from the object metadata, without decoding the rest of the
// metadata. Returns nil if the metadata has no version.
func (o Object) version() (_ *metadata.Version, err error) {
	if o.StorageVersion() != StorageVersion {
		return nil, ErrBadVersion
	}

	d, b := o.dataLength()
	if d < 0 {
		return nil, ErrMalformed
	}

	// The metadata is encoded as a struct (a not nil bool followed by its fields) and
	// its first fields are the object ID and collection ID, followed by the version.
	decoder := lani.NewDecoder(o[1+d+b:])

	var notNil bool
	if notNil, err = decoder.DecodeBool(); err != nil {
		return nil, err
	}

	if !notNil {
		return nil, nil
	}

	for range 2 {
		if _, err = decoder.DecodeULID(); err != nil {
			return nil, err
		}
	}

	vers := &metadata.Version{}
	var isNil bool
	if isNil, err = decoder.DecodeStruct(vers); err != nil {
		return nil, err
	}

	if isNil {
		return nil, nil
	}
	return vers, nil
}

func (o Object) dataLength() (int, int) {
	if len(o) == 0 {
		return -1, -1
	}

	j := min(1+binary.MaxVarintLen64, len(o)-1)

	if j < 1 {
		return -1, -1
	}

	rl, k := binary.Uvarint(o[1:j])
	if k <= 0 {
		return -1, -1
	}

	// The data must fit within the object, otherwise slicing the data or the metadata
	// that follows it would panic.
	if rl > uint64(len(o)-1-k) {
		return -1, -1
	}

	return int(rl), k
}
