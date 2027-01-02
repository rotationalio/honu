package metadata

import (
	"encoding"
	"io"
	"time"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

//go:generate msgp
//msgp:timezone utc
//msgp:replace ulid.ULID with:[16]byte
//msgp:replace region.Region with:uint32

// SystemDatabase is the name of the system database, which holds the collections that
// belong to the whole replica. The name is reserved: no other database can have it.
const SystemDatabase = "honu"

// A Database is a named set of collections that is stored and managed apart from every
// other database on the replica. Its metadata is stored as a versioned record in the
// databases collection of the system database, which replicates it.
//
// The owner, group, permissions, and ACL control access to the database. The write
// regions are the regions the database has been written from. The encryption and
// compression are the defaults for new collections that do not set their own. The
// version is compared by replication and is the ETag of the database; the created and
// modified times are for people to read.
type Database struct {
	ID           ulid.ULID    `json:"id" msg:"id"`
	Name         string       `json:"name" msg:"name"`
	Version      *Version     `json:"version" msg:"version"`
	Owner        ulid.ULID    `json:"owner" msg:"owner"`
	Group        ulid.ULID    `json:"group" msg:"group"`
	Permissions  uint8        `json:"permissions,omitempty" msg:"permissions,omitempty"`
	ACL          AccessList   `json:"acl,omitempty" msg:"acl,omitzero"`
	WriteRegions RegionList   `json:"write_regions,omitempty" msg:"write_regions,omitzero"`
	Encryption   *Encryption  `json:"encryption,omitempty" msg:"encryption,omitempty"`
	Compression  *Compression `json:"compression,omitempty" msg:"compression,omitempty"`
	Flags        uint8        `json:"flags,omitempty" msg:"flags,omitempty"`
	Created      time.Time    `json:"created,omitzero" msg:"created,omitzero"`
	Modified     time.Time    `json:"modified,omitzero" msg:"modified,omitzero"`
}

var (
	_ lani.Encodable             = (*Database)(nil)
	_ lani.Decodable             = (*Database)(nil)
	_ encoding.BinaryMarshaler   = (*Database)(nil)
	_ encoding.BinaryUnmarshaler = (*Database)(nil)
	_ io.WriterTo                = (*Database)(nil)
	_ io.ReaderFrom              = (*Database)(nil)
)

// Returns the name of the database if it is set, otherwise returns the ULID.
func (db *Database) String() string {
	if db.Name != "" {
		return db.Name
	}
	return db.ID.String()
}

// Canonicalize replaces the name of the database with its canonical form (see
// CanonicalName), which is how it is stored.
func (db *Database) Canonicalize() {
	db.Name = CanonicalName(db.Name)
}

// Returns true if the database version is a tombstone, e.g. the database was dropped.
func (db *Database) IsTombstone() bool {
	return db.Version != nil && db.Version.Tombstone
}

// Validate returns ValidationErrors that list every field of the database that prevents
// it from being created: a name that is not a valid identifier (see ValidateName) or
// that is reserved for the system database, an encryption algorithm in the wrong field
// (see Encryption.Validate), or an unknown compression algorithm or level (see
// Compression.Validate). errors.Is reports the error that each field was rejected with,
// such as ErrEmptyName or ErrReservedName.
func (db *Database) Validate() (err error) {
	var fields []*errors.FieldError
	if err = ValidateName(db.Name); err != nil {
		fields = append(fields, errors.InvalidField("name", err))
	} else if CanonicalName(db.Name) == SystemDatabase {
		fields = append(fields, errors.InvalidField("name", errors.ErrReservedName))
	}

	if db.Encryption != nil {
		for _, field := range db.Encryption.validate() {
			fields = append(fields, field.Subfield("encryption"))
		}
	}

	if db.Compression != nil {
		for _, field := range db.Compression.validate() {
			fields = append(fields, field.Subfield("compression"))
		}
	}

	return errors.ValidationError(nil, fields...)
}

// IndexKeys returns the index keys of a field of the database, so that the catalog can
// be indexed (see index.Document). The fields are:
//
//   - "id", "owner", "group": ULID
//   - "name": STRING
//   - "created", "modified": TIME
//   - "acl.client_id": the ULID of the client of each entry of the ACL
//   - "acl.permissions": the permissions of each entry of the ACL, as a UINT
//   - "write_regions": the number of each region, as a UINT
//
// Any other field is missing from the database and has no keys. See RecordIndexKeys
// for null values and errors.
func (db *Database) IndexKeys(field *Field) ([]keys.Index, error) {
	var values []any
	switch field.Name {
	case "id":
		values = []any{db.ID}
	case "name":
		values = []any{db.Name}
	case "owner":
		values = []any{db.Owner}
	case "group":
		values = []any{db.Group}
	case "created":
		values = []any{db.Created}
	case "modified":
		values = []any{db.Modified}
	case "acl.client_id":
		for _, ac := range db.ACL {
			if ac != nil {
				values = append(values, ac.ClientID)
			}
		}
	case "acl.permissions":
		for _, ac := range db.ACL {
			if ac != nil {
				values = append(values, uint64(ac.Permissions))
			}
		}
	case "write_regions":
		for _, r := range db.WriteRegions {
			values = append(values, uint64(r))
		}
	}
	return RecordIndexKeys(field, values...)
}

// Modifies the database in place to be a tombstone version, which is written when the
// database is dropped: the version is replaced with the next version, marked as a
// tombstone, and every field other than the ID, name, owner, group, and created time is
// cleared.
func (db *Database) Tombstone(pid lamport.PID, region region.Region) {
	tombstone := &Version{
		Scalar:    pid.Next(&db.Version.Scalar),
		Region:    region,
		Parent:    &db.Version.Scalar,
		Tombstone: true,
		Created:   time.Now(),
	}

	db.Version = tombstone
	db.Permissions = 0
	db.ACL = nil
	db.WriteRegions = nil
	db.Encryption = nil
	db.Compression = nil
	db.Flags = 0
	db.Modified = tombstone.Created
}

//===========================================================================
// Lani Encoding
//===========================================================================

func (db *Database) Size() (s int) {
	// ID (ULID) and Name
	s = 16 + sizeBytes(len(db.Name))

	// Structs that may be nil are encoded with a not nil bool followed by the struct.
	s += 1
	if db.Version != nil {
		s += db.Version.Size()
	}

	// Owner and Group (ULIDs) and Permissions (uint8)
	s += 16 + 16 + 1

	// ACL list length followed by each access control struct
	s += lani.SizeUvarint(uint64(len(db.ACL)))
	for _, ac := range db.ACL {
		s += 1
		if ac != nil {
			s += ac.Size()
		}
	}

	s += sizeRegions(db.WriteRegions)

	s += 1
	if db.Encryption != nil {
		s += db.Encryption.Size()
	}

	s += 1
	if db.Compression != nil {
		s += db.Compression.Size()
	}

	// Flags (uint8)
	s += 1

	s += lani.SizeTime(db.Created)
	s += lani.SizeTime(db.Modified)
	return
}

func (db *Database) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(db.ID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(db.Name); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(db.Version); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(db.Owner); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeULID(db.Group); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(db.Permissions); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint64(uint64(len(db.ACL))); err != nil {
		return n + m, err
	}
	n += m

	for _, ac := range db.ACL {
		if m, err = e.EncodeStruct(ac); err != nil {
			return n + m, err
		}
		n += m
	}

	if m, err = encodeRegions(e, db.WriteRegions); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(db.Encryption); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(db.Compression); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(db.Flags); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(db.Created); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(db.Modified); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (db *Database) Decode(d *lani.Decoder) (err error) {
	// Setup nested structs
	db.Version = &Version{}
	db.Encryption = &Encryption{}
	db.Compression = &Compression{}

	if db.ID, err = d.DecodeULID(); err != nil {
		return err
	}

	if db.Name, err = d.DecodeString(); err != nil {
		return err
	}

	var isNil bool
	if isNil, err = d.DecodeStruct(db.Version); err != nil {
		return err
	} else if isNil {
		db.Version = nil
	}

	if db.Owner, err = d.DecodeULID(); err != nil {
		return err
	}

	if db.Group, err = d.DecodeULID(); err != nil {
		return err
	}

	if db.Permissions, err = d.DecodeUint8(); err != nil {
		return err
	}

	// Decode the ACLs; the count is untrusted so the list grows as it is decoded.
	var nACLs uint64
	if nACLs, err = d.DecodeUint64(); err != nil {
		return err
	}

	db.ACL = nil
	if nACLs > 0 {
		db.ACL = make([]*AccessControl, 0, preallocate(nACLs))
		for i := uint64(0); i < nACLs; i++ {
			ac := &AccessControl{}
			if isNil, err = d.DecodeStruct(ac); err != nil {
				return err
			}
			if isNil {
				ac = nil
			}
			db.ACL = append(db.ACL, ac)
		}
	}

	if db.WriteRegions, err = decodeRegions(d); err != nil {
		return err
	}

	if isNil, err = d.DecodeStruct(db.Encryption); err != nil {
		return err
	} else if isNil {
		db.Encryption = nil
	}

	if isNil, err = d.DecodeStruct(db.Compression); err != nil {
		return err
	} else if isNil {
		db.Compression = nil
	}

	if db.Flags, err = d.DecodeUint8(); err != nil {
		return err
	}

	if db.Created, err = d.DecodeTime(); err != nil {
		return err
	}

	if db.Modified, err = d.DecodeTime(); err != nil {
		return err
	}

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (db *Database) MarshalBinary() ([]byte, error) {
	return lani.Marshal(db)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (db *Database) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, db)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (db *Database) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, db)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (db *Database) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, db)
}
