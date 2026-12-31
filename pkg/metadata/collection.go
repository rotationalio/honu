package metadata

import (
	"encoding"
	"fmt"
	"io"
	"time"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

//go:generate msgp
//msgp:timezone utc
//msgp:replace ulid.ULID with:[16]byte
//msgp:replace region.Region with:uint32

// RegionList is a list of regions, such as the regions that something was written from.
type RegionList []region.Region

// IsZero reports whether the list is empty. msgp calls it for fields tagged omitzero,
// so that an empty list is omitted, as it is in JSON.
func (r RegionList) IsZero() bool {
	return len(r) == 0
}

// Collections are subsets of the Store that allow access to related objects. Each
// object in a collection is prefixed by the collection ID, ensuring that the objects
// are grouped together and can be accessed efficiently.
type Collection struct {
	ID           ulid.ULID      `json:"id" msg:"id"`
	Name         string         `json:"name" msg:"name"`
	Version      *Version       `json:"version" msg:"version"`
	Owner        ulid.ULID      `json:"owner" msg:"owner"`
	Group        ulid.ULID      `json:"group" msg:"group"`
	Permissions  uint8          `json:"permissions,omitempty" msg:"permissions,omitempty"`
	ACL          AccessList     `json:"acl,omitempty" msg:"acl,omitzero"`
	WriteRegions RegionList     `json:"write_regions,omitempty" msg:"write_regions,omitzero"`
	Publisher    *Publisher     `json:"publisher,omitempty" msg:"publisher,omitempty"`
	Schema       *SchemaVersion `json:"schema,omitempty" msg:"schema,omitempty"`
	Encryption   *Encryption    `json:"encryption,omitempty" msg:"encryption,omitempty"`
	Compression  *Compression   `json:"compression,omitempty" msg:"compression,omitempty"`
	Flags        uint8          `json:"flags,omitempty" msg:"flags,omitempty"`
	Indexes      IndexList      `json:"indexes,omitempty" msg:"indexes,omitzero"`
	Created      time.Time      `json:"created,omitzero" msg:"created,omitzero"`
	Modified     time.Time      `json:"modified,omitzero" msg:"modified,omitzero"`
}

var (
	_ lani.Encodable             = (*Collection)(nil)
	_ lani.Decodable             = (*Collection)(nil)
	_ encoding.BinaryMarshaler   = (*Collection)(nil)
	_ encoding.BinaryUnmarshaler = (*Collection)(nil)
	_ io.WriterTo                = (*Collection)(nil)
	_ io.ReaderFrom              = (*Collection)(nil)
)

// Returns the name of the collection if it is set, otherwise returns the ULID.
func (c *Collection) String() string {
	if c.Name != "" {
		return c.Name
	}
	return c.ID.String()
}

// Canonicalize replaces the name of the collection and the names of its indexes with
// their canonical forms (see CanonicalName), which is how they are stored.
func (c *Collection) Canonicalize() {
	c.Name = CanonicalName(c.Name)
	for _, idx := range c.Indexes {
		if idx != nil {
			idx.Canonicalize()
		}
	}
}

// Returns true if the collection version is a tombstone, e.g. the collection was dropped.
func (c *Collection) IsTombstone() bool {
	return c.Version != nil && c.Version.Tombstone
}

// Validate returns ValidationErrors that list every field of the collection that
// prevents it from being created: a name that is not a valid identifier (see
// ValidateName), an invalid index (see Index.Validate), an index with the name of an
// earlier index, an encryption algorithm in the wrong field (see Encryption.Validate),
// or an unknown compression algorithm or level (see Compression.Validate).
// errors.Is reports the error that each field was rejected with, such as ErrEmptyName
// or ErrIndexType.
func (c *Collection) Validate() (err error) {
	var fields []*errors.FieldError
	if err = ValidateName(c.Name); err != nil {
		fields = append(fields, errors.InvalidField("name", err))
	}

	names := make(map[string]struct{}, len(c.Indexes))
	for i, idx := range c.Indexes {
		if idx == nil {
			fields = append(fields, errors.InvalidField(fmt.Sprintf("indexes[%d]", i), errors.ErrIndexField))
			continue
		}

		for _, field := range idx.validate() {
			fields = append(fields, field.SubfieldArray("indexes", i))
		}

		// An empty or invalid name is already reported by the index. Names that differ
		// only in case are the same name.
		name := CanonicalName(idx.Name)
		if _, ok := names[name]; ok && name != "" {
			fields = append(fields, errors.InvalidField("name", errors.ErrDuplicateIndex).SubfieldArray("indexes", i))
		}
		names[name] = struct{}{}
	}

	if c.Encryption != nil {
		for _, field := range c.Encryption.validate() {
			fields = append(fields, field.Subfield("encryption"))
		}
	}

	if c.Compression != nil {
		for _, field := range c.Compression.validate() {
			fields = append(fields, field.Subfield("compression"))
		}
	}

	return errors.ValidationError(nil, fields...)
}

// Modifies the current collection in place to be a tombstone version, removing all
// non-essential fields and updating the version as a tombstone version.
// NOTE: ID, name, owner, group, created, and modified are preserved.
func (c *Collection) Tombstone(pid lamport.PID, region region.Region) {
	tombstone := &Version{
		Scalar:    pid.Next(&c.Version.Scalar),
		Region:    region,
		Parent:    &c.Version.Scalar,
		Tombstone: true,
		Created:   time.Now(),
	}

	c.Version = tombstone
	c.Permissions = 0
	c.ACL = nil
	c.WriteRegions = nil
	c.Publisher = nil
	c.Schema = nil
	c.Encryption = nil
	c.Compression = nil
	c.Flags = 0
	c.Indexes = nil
	c.Modified = tombstone.Created
}

func (c *Collection) Size() (s int) {
	// ID (ULID) and Name
	s = 16 + sizeBytes(len(c.Name))

	// Nilable structs are encoded with a not nil bool followed by the struct.
	s += 1
	if c.Version != nil {
		s += c.Version.Size()
	}

	// Owner and Group (ULIDs) and Permissions (uint8)
	s += 16 + 16 + 1

	// ACL list length followed by each access control struct
	s += lani.SizeUvarint(uint64(len(c.ACL)))
	for _, ac := range c.ACL {
		s += 1
		if ac != nil {
			s += ac.Size()
		}
	}

	s += sizeRegions(c.WriteRegions)

	s += 1
	if c.Publisher != nil {
		s += c.Publisher.Size()
	}

	s += 1
	if c.Schema != nil {
		s += c.Schema.Size()
	}

	s += 1
	if c.Encryption != nil {
		s += c.Encryption.Size()
	}

	s += 1
	if c.Compression != nil {
		s += c.Compression.Size()
	}

	// Flags (uint8)
	s += 1

	// Indexes list length followed by each index struct
	s += lani.SizeUvarint(uint64(len(c.Indexes)))
	for _, idx := range c.Indexes {
		s += 1
		if idx != nil {
			s += idx.Size()
		}
	}

	s += lani.SizeTime(c.Created)
	s += lani.SizeTime(c.Modified)
	return
}

func (c *Collection) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(c.ID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(c.Name); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(c.Version); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(c.Owner); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(c.Group); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(c.Permissions); err != nil {
		return n + m, err
	}
	n += m

	// Encode ACL length
	if m, err = e.EncodeUint64(uint64(len(c.ACL))); err != nil {
		return n + m, err
	}
	n += m

	// Encode each ACL entry
	for _, ac := range c.ACL {
		if m, err = e.EncodeStruct(ac); err != nil {
			return n + m, err
		}
		n += m
	}

	if m, err = encodeRegions(e, c.WriteRegions); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(c.Publisher); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(c.Schema); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(c.Encryption); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(c.Compression); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(c.Flags); err != nil {
		return n + m, err
	}
	n += m

	// Encode Index length
	if m, err = e.EncodeUint64(uint64(len(c.Indexes))); err != nil {
		return n + m, err
	}
	n += m

	// Encode each Index entry
	for _, idx := range c.Indexes {
		if m, err = e.EncodeStruct(idx); err != nil {
			return n + m, err
		}
		n += m
	}

	if m, err = e.EncodeTime(c.Created); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(c.Modified); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (c *Collection) Decode(d *lani.Decoder) (err error) {
	// Setup nested structs
	c.Version = &Version{}
	c.Publisher = &Publisher{}
	c.Schema = &SchemaVersion{}
	c.Encryption = &Encryption{}
	c.Compression = &Compression{}

	if c.ID, err = d.DecodeULID(); err != nil {
		return err
	}

	if c.Name, err = d.DecodeString(); err != nil {
		return err
	}

	var isNil bool
	if isNil, err := d.DecodeStruct(c.Version); err != nil {
		return err
	} else if isNil {
		c.Version = nil
	}

	if c.Owner, err = d.DecodeULID(); err != nil {
		return err
	}

	if c.Group, err = d.DecodeULID(); err != nil {
		return err
	}

	if c.Permissions, err = d.DecodeUint8(); err != nil {
		return err
	}

	// Read the number of ACLs stored
	var nACLs uint64
	if nACLs, err = d.DecodeUint64(); err != nil {
		return err
	}

	// Decode all ACLs; the count is untrusted so the list grows as it is decoded.
	c.ACL = nil
	if nACLs > 0 {
		c.ACL = make([]*AccessControl, 0, preallocate(nACLs))
		for i := uint64(0); i < nACLs; i++ {
			ac := &AccessControl{}
			if isNil, err = d.DecodeStruct(ac); err != nil {
				return err
			}
			if isNil {
				ac = nil
			}
			c.ACL = append(c.ACL, ac)
		}
	}

	if c.WriteRegions, err = decodeRegions(d); err != nil {
		return err
	}

	if isNil, err = d.DecodeStruct(c.Publisher); err != nil {
		return err
	} else if isNil {
		c.Publisher = nil
	}

	if isNil, err = d.DecodeStruct(c.Schema); err != nil {
		return err
	} else if isNil {
		c.Schema = nil
	}

	if isNil, err = d.DecodeStruct(c.Encryption); err != nil {
		return err
	} else if isNil {
		c.Encryption = nil
	}

	if isNil, err = d.DecodeStruct(c.Compression); err != nil {
		return err
	} else if isNil {
		c.Compression = nil
	}

	if c.Flags, err = d.DecodeUint8(); err != nil {
		return err
	}

	// Read the number of Indexes stored
	var nIndexes uint64
	if nIndexes, err = d.DecodeUint64(); err != nil {
		return err
	}

	// Decode all Indexes; the count is untrusted so the list grows as it is decoded.
	c.Indexes = nil
	if nIndexes > 0 {
		c.Indexes = make([]*Index, 0, preallocate(nIndexes))
		for i := uint64(0); i < nIndexes; i++ {
			idx := &Index{}
			if isNil, err = d.DecodeStruct(idx); err != nil {
				return err
			}
			if isNil {
				idx = nil
			}
			c.Indexes = append(c.Indexes, idx)
		}
	}

	if c.Created, err = d.DecodeTime(); err != nil {
		return err
	}

	if c.Modified, err = d.DecodeTime(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (c *Collection) MarshalBinary() ([]byte, error) {
	return lani.Marshal(c)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (c *Collection) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, c)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (c *Collection) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, c)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (c *Collection) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, c)
}
