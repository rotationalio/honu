package metadata

import (
	"encoding"
	"io"
	"time"

	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

//===========================================================================
// Metadata Storage
//===========================================================================

type Metadata struct {
	ObjectID     ulid.ULID        `json:"oid" msg:"oid"`
	CollectionID ulid.ULID        `json:"collection" msg:"collection"`
	Version      *Version         `json:"version" msg:"version"`
	Schema       *SchemaVersion   `json:"schema,omitempty" msg:"schema,omitempty"`
	MIME         string           `json:"mime" msg:"mime"`
	Owner        ulid.ULID        `json:"owner" msg:"owner"`
	Group        ulid.ULID        `json:"group" msg:"group"`
	Permissions  uint8            `json:"permissions" msg:"permissions"`
	ACL          []*AccessControl `json:"acl,omitempty" msg:"acl,omitempty"`
	WriteRegions region.Regions   `json:"write_regions,omitempty" msg:"write_regions,omitempty"`
	Publisher    *Publisher       `json:"publisher,omitempty" msg:"publisher,omitempty"`
	Encryption   *Encryption      `json:"encryption,omitempty" msg:"encryption,omitempty"`
	Compression  *Compression     `json:"compression,omitempty" msg:"compression,omitempty"`
	Flags        uint8            `json:"flags" msg:"flags"`
	Created      time.Time        `json:"created,omitzero" msg:"created,omitzero"`
	Modified     time.Time        `json:"modified,omitzero" msg:"modified,omitzero"`
	key          keys.Key         `json:"-" msg:"-"`
}

//===========================================================================
// Metadata Helper Methods
//===========================================================================

// IsTombstone returns true if the version is a tombstone, which includes a destroy
// marker (see IsDestroyed).
func (m *Metadata) IsTombstone() bool {
	return m.Version != nil && m.Version.Tombstone
}

// IsDestroyed returns true if the version is a destroy marker: a tombstone written
// when the version history of the object was removed.
func (m *Metadata) IsDestroyed() bool {
	return m.Version != nil && m.Version.Tombstone && m.Version.Destroyed
}

// Modifies the current metadata in place to be a tombstone version that follows the
// current version, removing all non-essential fields. The object ID, collection ID,
// owner, group, and creation time are preserved; the modification time is the time
// of the tombstone version.
func (m *Metadata) Tombstone(pid lamport.PID, region region.Region) {
	parent := m.Version.Scalar
	tombstone := &Version{
		Scalar:    pid.Next(&parent),
		Region:    region,
		Parent:    &parent,
		Tombstone: true,
		Created:   time.Now(),
	}

	m.Version = tombstone
	m.Schema = nil
	m.MIME = ""
	m.Permissions = 0
	m.ACL = nil
	m.WriteRegions = nil
	m.Publisher = nil
	m.Encryption = nil
	m.Compression = nil
	m.Flags = 0
	m.Modified = tombstone.Created

	// The cached key was computed from the previous version.
	m.key = nil
}

// Modifies the current metadata in place to be a destroy marker that follows the
// current version: a tombstone version (see Tombstone) that is also flagged as
// destroyed, recording that the version history before it was removed.
func (m *Metadata) Destroy(pid lamport.PID, region region.Region) {
	m.Tombstone(pid, region)
	m.Version.Destroyed = true
}

//===========================================================================
// Metadata Serialization
//===========================================================================

var (
	_ lani.Encodable             = (*Metadata)(nil)
	_ lani.Decodable             = (*Metadata)(nil)
	_ encoding.BinaryMarshaler   = (*Metadata)(nil)
	_ encoding.BinaryUnmarshaler = (*Metadata)(nil)
	_ io.WriterTo                = (*Metadata)(nil)
	_ io.ReaderFrom              = (*Metadata)(nil)
)

func (o *Metadata) Key() keys.Key {
	if o.key == nil {
		o.key = keys.New(o.ObjectID, &o.Version.Scalar)
	}
	return o.key
}

func (o *Metadata) Size() (s int) {
	// ObjectID and CollectionID (ULIDs)
	s = 16 + 16

	// Nilable structs are encoded with a not nil bool followed by the struct.
	s += 1
	if o.Version != nil {
		s += o.Version.Size()
	}

	s += 1
	if o.Schema != nil {
		s += o.Schema.Size()
	}

	s += sizeBytes(len(o.MIME))

	// Owner and Group (ULIDs) and Permissions (uint8)
	s += 16 + 16 + 1

	// ACL list length followed by each access control struct
	s += lani.SizeUvarint(uint64(len(o.ACL)))
	for _, ac := range o.ACL {
		s += 1
		if ac != nil {
			s += ac.Size()
		}
	}

	s += sizeRegions(o.WriteRegions)

	s += 1
	if o.Publisher != nil {
		s += o.Publisher.Size()
	}

	s += 1
	if o.Encryption != nil {
		s += o.Encryption.Size()
	}

	s += 1
	if o.Compression != nil {
		s += o.Compression.Size()
	}

	// Flags (uint8)
	s += 1

	s += lani.SizeTime(o.Created)
	s += lani.SizeTime(o.Modified)
	return
}

func (o *Metadata) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(o.ObjectID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(o.CollectionID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(o.Version); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(o.Schema); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(o.MIME); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(o.Owner); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(o.Group); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(o.Permissions); err != nil {
		return n + m, err
	}
	n += m

	// Encode ACL length
	if m, err = e.EncodeUint64(uint64(len(o.ACL))); err != nil {
		return n + m, err
	}
	n += m

	// Encode each ACL
	for _, ac := range o.ACL {
		if m, err = e.EncodeStruct(ac); err != nil {
			return n + m, err
		}
		n += m
	}

	if m, err = encodeRegions(e, o.WriteRegions); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(o.Publisher); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(o.Encryption); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(o.Compression); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(o.Flags); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(o.Created); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(o.Modified); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (o *Metadata) Decode(d *lani.Decoder) (err error) {
	// The cached key is computed from the previously decoded fields.
	o.key = nil

	// Setup nested structs
	o.Version = &Version{}
	o.Schema = &SchemaVersion{}
	o.Publisher = &Publisher{}
	o.Encryption = &Encryption{}
	o.Compression = &Compression{}

	if o.ObjectID, err = d.DecodeULID(); err != nil {
		return err
	}

	if o.CollectionID, err = d.DecodeULID(); err != nil {
		return err
	}

	var isNil bool
	if isNil, err = d.DecodeStruct(o.Version); err != nil {
		return err
	} else if isNil {
		o.Version = nil
	}

	if isNil, err = d.DecodeStruct(o.Schema); err != nil {
		return err
	} else if isNil {
		o.Schema = nil
	}

	if o.MIME, err = d.DecodeString(); err != nil {
		return err
	}

	if o.Owner, err = d.DecodeULID(); err != nil {
		return err
	}

	if o.Group, err = d.DecodeULID(); err != nil {
		return err
	}

	if o.Permissions, err = d.DecodeUint8(); err != nil {
		return err
	}

	// Read the number of ACLs stored
	var nACLs uint64
	if nACLs, err = d.DecodeUint64(); err != nil {
		return err
	}

	// Decode all ACLs; the count is untrusted so the list grows as it is decoded.
	o.ACL = nil
	if nACLs > 0 {
		o.ACL = make([]*AccessControl, 0, preallocate(nACLs))
		for i := uint64(0); i < nACLs; i++ {
			ac := &AccessControl{}
			if isNil, err = d.DecodeStruct(ac); err != nil {
				return err
			}
			if isNil {
				ac = nil
			}
			o.ACL = append(o.ACL, ac)
		}
	}

	if o.WriteRegions, err = decodeRegions(d); err != nil {
		return err
	}

	if isNil, err = d.DecodeStruct(o.Publisher); err != nil {
		return err
	} else if isNil {
		o.Publisher = nil
	}

	if isNil, err = d.DecodeStruct(o.Encryption); err != nil {
		return err
	} else if isNil {
		o.Encryption = nil
	}

	if isNil, err = d.DecodeStruct(o.Compression); err != nil {
		return err
	} else if isNil {
		o.Compression = nil
	}

	if o.Flags, err = d.DecodeUint8(); err != nil {
		return err
	}

	if o.Created, err = d.DecodeTime(); err != nil {
		return err
	}

	if o.Modified, err = d.DecodeTime(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *Metadata) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *Metadata) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *Metadata) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *Metadata) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}
