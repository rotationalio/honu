package object_test

import (
	"time"

	"go.rtnl.ai/honu/pkg/metadata"
)

//go:generate msgp -file mirror_test.go -o mirror_gen_test.go -unexported -tests=false

//===========================================================================
// Mirror Types
//===========================================================================

// The plain mirror types have the same fields and msg tags as the object and metadata
// types but none of their methods. Gob serializes them with reflection rather than with
// the MarshalBinary methods of the metadata types, and msgp generates the msgpack
// methods in mirror_gen_test.go from them (msgp is installed by the CI workflow). The
// metadata types are copied from pkg/metadata/mirror_test.go because test files
// cannot be imported by another package.
type plainObject struct {
	StorageVersion uint8          `msg:"storage_version"`
	Data           []byte         `msg:"data"`
	Metadata       *plainMetadata `msg:"metadata"`
}

type plainMetadata struct {
	ObjectID     [16]byte              `msg:"oid"`
	CollectionID [16]byte              `msg:"collection"`
	Version      *plainVersion         `msg:"version"`
	Schema       *plainSchemaVersion   `msg:"schema,omitempty"`
	MIME         string                `msg:"mime"`
	Owner        [16]byte              `msg:"owner"`
	Group        [16]byte              `msg:"group"`
	Permissions  uint8                 `msg:"permissions"`
	ACL          []*plainAccessControl `msg:"acl,omitempty"`
	WriteRegions []uint32              `msg:"write_regions,omitempty"`
	Publisher    *plainPublisher       `msg:"publisher,omitempty"`
	Encryption   *plainEncryption      `msg:"encryption,omitempty"`
	Compression  *plainCompression     `msg:"compression,omitempty"`
	Flags        uint8                 `msg:"flags"`
	Created      time.Time             `msg:"created"`
	Modified     time.Time             `msg:"modified"`
}

type plainScalar struct {
	PID uint32 `msg:"pid"`
	VID uint64 `msg:"vid"`
}

type plainVersion struct {
	Scalar    plainScalar  `msg:"scalar"`
	Region    uint32       `msg:"region"`
	Parent    *plainScalar `msg:"parent,omitempty"`
	Tombstone bool         `msg:"tombstone,omitempty"`
	Destroyed bool         `msg:"destroyed,omitempty"`
	Created   time.Time    `msg:"created"`
}

type plainSchemaVersion struct {
	Name  string `msg:"name"`
	Major uint32 `msg:"major"`
	Minor uint32 `msg:"minor"`
	Patch uint32 `msg:"patch"`
}

type plainAccessControl struct {
	ClientID    [16]byte `msg:"client_id"`
	Permissions uint8    `msg:"permissions"`
}

type plainPublisher struct {
	PublisherID [16]byte `msg:"publisher_id"`
	ClientID    [16]byte `msg:"client_id"`
	IPAddress   []byte   `msg:"ipaddr"`
	UserAgent   string   `msg:"user_agent,omitempty"`
}

type plainEncryption struct {
	PublicKeyID         string `msg:"public_key_id,omitempty"`
	EncryptionKey       []byte `msg:"encryption_key,omitempty"`
	HMACSecret          []byte `msg:"hmac_secret,omitempty"`
	Signature           []byte `msg:"signature,omitempty"`
	SealingAlgorithm    uint8  `msg:"sealing_algorithm,omitempty"`
	EncryptionAlgorithm uint8  `msg:"encryption_algorithm"`
	SignatureAlgorithm  uint8  `msg:"signature_algorithm,omitempty"`
}

type plainCompression struct {
	Algorithm uint8 `msg:"algorithm"`
	Level     int64 `msg:"level,omitempty"`
}

func newPlainMetadata(m *metadata.Metadata) *plainMetadata {
	out := &plainMetadata{
		ObjectID:     m.ObjectID,
		CollectionID: m.CollectionID,
		MIME:         m.MIME,
		Owner:        m.Owner,
		Group:        m.Group,
		Permissions:  m.Permissions,
		Flags:        m.Flags,
		Created:      m.Created,
		Modified:     m.Modified,
	}

	if v := m.Version; v != nil {
		out.Version = &plainVersion{
			Scalar:    plainScalar{PID: v.Scalar.PID, VID: v.Scalar.VID},
			Region:    uint32(v.Region),
			Tombstone: v.Tombstone,
			Destroyed: v.Destroyed,
			Created:   v.Created,
		}
		if v.Parent != nil {
			out.Version.Parent = &plainScalar{PID: v.Parent.PID, VID: v.Parent.VID}
		}
	}

	if s := m.Schema; s != nil {
		out.Schema = &plainSchemaVersion{Name: s.Name, Major: s.Major, Minor: s.Minor, Patch: s.Patch}
	}

	for _, ac := range m.ACL {
		out.ACL = append(out.ACL, &plainAccessControl{ClientID: ac.ClientID, Permissions: ac.Permissions})
	}

	for _, r := range m.WriteRegions {
		out.WriteRegions = append(out.WriteRegions, uint32(r))
	}

	if p := m.Publisher; p != nil {
		out.Publisher = &plainPublisher{PublisherID: p.PublisherID, ClientID: p.ClientID, IPAddress: p.IPAddress, UserAgent: p.UserAgent}
	}

	if e := m.Encryption; e != nil {
		out.Encryption = &plainEncryption{
			PublicKeyID:         e.PublicKeyID,
			EncryptionKey:       e.EncryptionKey,
			HMACSecret:          e.HMACSecret,
			Signature:           e.Signature,
			SealingAlgorithm:    uint8(e.SealingAlgorithm),
			EncryptionAlgorithm: uint8(e.EncryptionAlgorithm),
			SignatureAlgorithm:  uint8(e.SignatureAlgorithm),
		}
	}

	if c := m.Compression; c != nil {
		out.Compression = &plainCompression{Algorithm: uint8(c.Algorithm), Level: c.Level}
	}

	return out
}

// Returns a copy of the object with the times of its metadata in UTC (see utc of
// plainMetadata).
func (o *plainObject) utc() *plainObject {
	out := *o
	if o.Metadata != nil {
		out.Metadata = o.Metadata.utc()
	}
	return &out
}

// Returns a copy of the metadata with its times in UTC. Msgpack decodes times in the
// local time zone, so decoded metadata is compared to the original after converting
// its times to UTC; the instants are the same.
func (m *plainMetadata) utc() *plainMetadata {
	out := *m
	out.Created = m.Created.UTC()
	out.Modified = m.Modified.UTC()
	if m.Version != nil {
		vers := *m.Version
		vers.Created = m.Version.Created.UTC()
		out.Version = &vers
	}
	return &out
}
