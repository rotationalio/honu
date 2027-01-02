package golden

import (
	"encoding/json"
	"net"
	"time"

	api "go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// The directory of the type vectors in the archive. Each file is a frame, the bytes
// that lani.Marshal returns, which is how a value is sent in a request or reply body.
const types = "types"

// Type vector types: the name of each Go type that is encoded with lani.
const (
	TypeAccessControl         = "AccessControl"
	TypeCollection            = "Collection"
	TypeCompression           = "Compression"
	TypeDatabase              = "Database"
	TypeEncryption            = "Encryption"
	TypeField                 = "Field"
	TypeIndex                 = "Index"
	TypeMetadata              = "Metadata"
	TypePeer                  = "Peer"
	TypePublisher             = "Publisher"
	TypeScalar                = "Scalar"
	TypeSchemaVersion         = "SchemaVersion"
	TypeVersion               = "Version"
	TypeAuthenticateReply     = "AuthenticateReply"
	TypeAuthenticateRequest   = "AuthenticateRequest"
	TypeChangePasswordRequest = "ChangePasswordRequest"
	TypeCountReply            = "CountReply"
	TypeCreateUserRequest     = "CreateUserRequest"
	TypeDetailError           = "DetailError"
	TypeReply                 = "Reply"
	TypeRestoreRequest        = "RestoreRequest"
	TypeStatusReply           = "StatusReply"
	TypeStreamStatus          = "StreamStatus"
	TypeUser                  = "User"
)

func init() {
	framed[metadata.AccessControl](TypeAccessControl)
	framed[metadata.Collection](TypeCollection)
	framed[metadata.Compression](TypeCompression)
	framed[metadata.Database](TypeDatabase)
	framed[metadata.Encryption](TypeEncryption)
	framed[metadata.Field](TypeField)
	framed[metadata.Index](TypeIndex)
	framed[metadata.Metadata](TypeMetadata)
	framed[metadata.Peer](TypePeer)
	framed[metadata.Publisher](TypePublisher)
	framed[lamport.Scalar](TypeScalar)
	framed[metadata.SchemaVersion](TypeSchemaVersion)
	framed[metadata.Version](TypeVersion)
	framed[api.AuthenticateRequest](TypeAuthenticateRequest)
	framed[api.AuthenticateReply](TypeAuthenticateReply)
	framed[api.CountReply](TypeCountReply)
	framed[api.DetailError](TypeDetailError)
	framed[api.Reply](TypeReply)
	framed[api.RestoreRequest](TypeRestoreRequest)
	framed[api.StatusReply](TypeStatusReply)
	framed[api.StreamStatus](TypeStreamStatus)
	framed[api.User](TypeUser)
	framed[api.CreateUserRequest](TypeCreateUserRequest)
	framed[api.ChangePasswordRequest](TypeChangePasswordRequest)
}

// A pointer to a type that is encoded with lani.
type laniType[T any] interface {
	*T
	lani.Encodable
	lani.Decodable
}

// Registers a codec for a type whose values are pointers that are marshaled as frames
// and described in the JSON of the REST API.
func framed[T any, P laniType[T]](name string) {
	cast := func(v any) (P, error) {
		p, ok := v.(P)
		if !ok {
			return nil, errors.Fmt("%w: %T is not *%s", ErrTypeMismatch, v, name)
		}
		return p, nil
	}

	codecs[name] = codec{
		dir: types,
		encode: func(v any) ([]byte, error) {
			p, err := cast(v)
			if err != nil {
				return nil, err
			}
			return lani.Marshal(p)
		},
		decode: func(data []byte) (any, error) {
			p := P(new(T))
			if err := lani.Unmarshal(data, p); err != nil {
				return nil, err
			}
			return p, nil
		},
		json: func(v any) (json.RawMessage, error) {
			p, err := cast(v)
			if err != nil {
				return nil, err
			}
			return json.Marshal(p)
		},
	}
}

// Fixed values that the type vectors share.
var (
	objectID     = ulid.MustParse("01JZ8V4X3B5N8R9T2K7M6P4Q1S")
	collectionID = ulid.MustParse("01JZ8V2C6D9F3H5J7K1M4N8P0Q")
	ownerID      = ulid.MustParse("01JZ8TZ0A1B2C3D4E5F6G7H8J9")
	groupID      = ulid.MustParse("01JZ8TZ9K8J7H6G5F4E3D2C1B0")
	clientID     = ulid.MustParse("01JZ8V0Q1R2S3T4V5W6X7Y8Z90")
	publisherID  = ulid.MustParse("01JZ8V1A2B3C4D5E6F7G8H9J0K")
	indexID      = ulid.MustParse("01JZ8V3N4P5Q6R7S8T9V0W1X2Y")
	refID        = ulid.MustParse("01JZ8V3Z9Y8X7W6V5T4S3R2Q1P")
	databaseID   = ulid.MustParse("5FJZAP7ZR45VWHW37SFJ7R8Z8G")

	created  = time.Date(2025, time.September, 16, 12, 0, 0, 0, time.UTC)
	modified = time.Date(2025, time.October, 31, 17, 21, 32, 123456789, time.UTC)
)

// Returns the type vectors: each type with all of its fields set and, for types with
// optional fields, with only its required fields set. A field is optional if it is
// omitted from the JSON of the REST API when it is empty.
func typeVectors() []Vector {
	return []Vector{
		// Metadata types
		{Name: "Metadata-full", Type: TypeMetadata, Value: fullMetadata(), Description: "object metadata with every field set"},
		{Name: "Metadata-required", Type: TypeMetadata, Value: requiredMetadata(), Description: "object metadata with only its required fields set; nil structs and empty lists are still encoded"},
		{Name: "Version-full", Type: TypeVersion, Value: fullVersion(), Description: "a version with every field set: the scalar is inline, the parent is a nested struct"},
		{Name: "Version-required", Type: TypeVersion, Value: requiredVersion(), Description: "a version with only its required fields set: the first version of an object has no parent"},
		{Name: "Scalar-full", Type: TypeScalar, Value: &lamport.Scalar{PID: 8, VID: 12}, Description: "a lamport scalar: the PID and the VID as uvarints"},
		{Name: "SchemaVersion-full", Type: TypeSchemaVersion, Value: fullSchema(), Description: "a schema version: the name and the major, minor, and patch versions"},
		{Name: "AccessControl-full", Type: TypeAccessControl, Value: fullACL(), Description: "an access control entry: the client ID and its permissions"},
		{Name: "Publisher-full", Type: TypePublisher, Value: fullPublisher(), Description: "a publisher with every field set: the IP address is the bytes of the address"},
		{Name: "Publisher-required", Type: TypePublisher, Value: requiredPublisher(), Description: "a publisher with only its required fields set"},
		{Name: "Encryption-full", Type: TypeEncryption, Value: fullEncryption(), Description: "encryption with every field set: algorithms are uint8 codes"},
		{Name: "Encryption-required", Type: TypeEncryption, Value: requiredEncryption(), Description: "encryption with only its required field, the encryption algorithm, set"},
		{Name: "Compression-full", Type: TypeCompression, Value: fullCompression(), Description: "compression with every field set: the level is a zig-zag varint"},
		{Name: "Compression-required", Type: TypeCompression, Value: requiredCompression(), Description: "compression with only its required field, the algorithm, set"},
		{Name: "Database-full", Type: TypeDatabase, Value: fullDatabase(), Description: "a database with every field set"},
		{Name: "Database-required", Type: TypeDatabase, Value: requiredDatabase(), Description: "a database with only its required fields set; nil structs and empty lists are still encoded"},
		{Name: "Peer-full", Type: TypePeer, Value: fullPeer(), Description: "a peer with every field set: the addresses are a count followed by strings"},
		{Name: "Peer-required", Type: TypePeer, Value: requiredPeer(), Description: "a peer with only its required fields set; the empty address list, cluster, and network are still encoded"},
		{Name: "Collection-full", Type: TypeCollection, Value: fullCollection(), Description: "a collection with every field set"},
		{Name: "Collection-required", Type: TypeCollection, Value: requiredCollection(), Description: "a collection with only its required fields set; nil structs and empty lists are still encoded"},
		{Name: "Index-full", Type: TypeIndex, Value: fullIndex(), Description: "an index with every field set: the type is a uint8 code and the fields are nested structs"},
		{Name: "Field-full", Type: TypeField, Value: fullField(), Description: "an indexed field: the name, the type as a uint8 code, and the collection ID"},

		// API types
		{Name: "Reply-full", Type: TypeReply, Value: fullReply(), Description: "a reply with every field set: the detail errors are a count followed by nested structs"},
		{Name: "Reply-required", Type: TypeReply, Value: &api.Reply{Success: true}, Description: "a successful reply with only its required field set"},
		{Name: "DetailError-full", Type: TypeDetailError, Value: fullDetailError(), Description: "a detail error: the field and the error"},
		{Name: "StatusReply-full", Type: TypeStatusReply, Value: fullStatusReply(), Description: "a status reply with every field set"},
		{Name: "StatusReply-required", Type: TypeStatusReply, Value: &api.StatusReply{Status: "ok"}, Description: "a status reply with only its required field set"},
		{Name: "AuthenticateRequest-full", Type: TypeAuthenticateRequest, Value: fullAuthenticateRequest(), Description: "an authentication request: the username and the password as strings"},
		{Name: "AuthenticateReply-full", Type: TypeAuthenticateReply, Value: fullAuthenticateReply(), Description: "an authentication reply: the token as a string and the expiry as a time"},
		{Name: "User-full", Type: TypeUser, Value: fullUser(), Description: "a user with every field set: the ID, the username, and the times; a password is never part of a user"},
		{Name: "CreateUserRequest-full", Type: TypeCreateUserRequest, Value: &api.CreateUserRequest{Username: "ada", Password: "lovelace analytical engine"}, Description: "a request to create a user: the username and the password as strings"},
		{Name: "ChangePasswordRequest-full", Type: TypeChangePasswordRequest, Value: &api.ChangePasswordRequest{Password: "difference engine"}, Description: "a request to change a password: the new password as a string"},
		{Name: "CountReply-full", Type: TypeCountReply, Value: &api.CountReply{Count: 1_000_000}, Description: "a count reply: the count as a uvarint"},
		{Name: "RestoreRequest-full", Type: TypeRestoreRequest, Value: &api.RestoreRequest{Version: "8.12"}, Description: "a restore request: the version to restore as a string"},
		{Name: "StreamStatus-full", Type: TypeStreamStatus, Value: fullStreamStatus(), Description: "a stream status with every field set: the code is a uvarint"},
		{Name: "StreamStatus-required", Type: TypeStreamStatus, Value: &api.StreamStatus{Code: 200, Count: 3}, Description: "a stream status with only its required fields set"},
	}
}

//============================================================================
// Values with every field set
//============================================================================

func fullMetadata() *metadata.Metadata {
	return &metadata.Metadata{
		ObjectID:     objectID,
		CollectionID: collectionID,
		Version:      fullVersion(),
		Schema:       fullSchema(),
		MIME:         "application/json",
		Owner:        ownerID,
		Group:        groupID,
		Permissions:  0o64,
		ACL:          []*metadata.AccessControl{fullACL(), {ClientID: publisherID, Permissions: 0o4}},
		WriteRegions: region.Regions{region.LKE_US_EAST_1A, region.GCP_EUROPE_WEST_1B},
		Publisher:    fullPublisher(),
		Encryption:   fullEncryption(),
		Compression:  fullCompression(),
		Flags:        0x01,
		Created:      created,
		Modified:     modified,
	}
}

func fullVersion() *metadata.Version {
	return &metadata.Version{
		Scalar:    lamport.Scalar{PID: 8, VID: 12},
		Region:    region.LKE_US_EAST_1A,
		Parent:    &lamport.Scalar{PID: 8, VID: 11},
		Tombstone: true,
		Destroyed: true,
		Created:   modified,
	}
}

func fullSchema() *metadata.SchemaVersion {
	return &metadata.SchemaVersion{Name: "Person", Major: 1, Minor: 2, Patch: 3}
}

func fullACL() *metadata.AccessControl {
	return &metadata.AccessControl{ClientID: clientID, Permissions: 0o6}
}

func fullPublisher() *metadata.Publisher {
	return &metadata.Publisher{
		PublisherID: publisherID,
		ClientID:    clientID,
		IPAddress:   net.IPv4(192, 0, 2, 1).To4(),
		UserAgent:   "pyhonu/0.1.0",
	}
}

func fullEncryption() *metadata.Encryption {
	return &metadata.Encryption{
		PublicKeyID:         "key-2025",
		EncryptionKey:       sequence(32),
		HMACSecret:          sequence(16),
		Signature:           []byte{0xde, 0xad, 0xbe, 0xef},
		SealingAlgorithm:    metadata.RSA_OAEP_SHA512,
		EncryptionAlgorithm: metadata.AES256_GCM,
		SignatureAlgorithm:  metadata.HMAC_SHA256,
	}
}

func fullCompression() *metadata.Compression {
	return &metadata.Compression{Algorithm: metadata.GZIP, Level: -1}
}

func fullDatabase() *metadata.Database {
	return &metadata.Database{
		ID:           databaseID,
		Name:         "reef",
		Version:      &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 3}, Region: region.LKE_US_EAST_1A, Parent: &lamport.Scalar{PID: 8, VID: 2}, Tombstone: true, Created: modified},
		Owner:        ownerID,
		Group:        groupID,
		Permissions:  0o64,
		ACL:          []*metadata.AccessControl{fullACL()},
		WriteRegions: metadata.RegionList{region.LKE_US_EAST_1A},
		Encryption:   fullEncryption(),
		Compression:  fullCompression(),
		Flags:        0x01,
		Created:      created,
		Modified:     modified,
	}
}

func fullPeer() *metadata.Peer {
	return &metadata.Peer{
		PID:       8,
		Name:      "honu-a",
		Addresses: metadata.AddressList{"honu-a.example.com:3264", "[2001:db8::1]:3264"},
		Cluster:   "reef-cluster",
		Network:   "reef-vpc",
		Region:    region.LKE_US_EAST_1A,
		Version:   &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 3}, Region: region.LKE_US_EAST_1A, Parent: &lamport.Scalar{PID: 8, VID: 2}, Tombstone: true, Created: modified},
		Created:   created,
		Modified:  modified,
	}
}

func fullCollection() *metadata.Collection {
	return &metadata.Collection{
		ID:           collectionID,
		Name:         "people",
		Version:      &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 3}, Region: region.LKE_US_EAST_1A, Parent: &lamport.Scalar{PID: 8, VID: 2}, Tombstone: true, Destroyed: true, Created: modified},
		Owner:        ownerID,
		Group:        groupID,
		Permissions:  0o64,
		ACL:          []*metadata.AccessControl{fullACL()},
		WriteRegions: metadata.RegionList{region.LKE_US_EAST_1A},
		Publisher:    fullPublisher(),
		Schema:       fullSchema(),
		Encryption:   fullEncryption(),
		Compression:  fullCompression(),
		Flags:        0x01,
		Indexes:      []*metadata.Index{fullIndex()},
		Created:      created,
		Modified:     modified,
	}
}

func fullIndex() *metadata.Index {
	return &metadata.Index{
		ID:    indexID,
		Name:  "people_employer",
		Type:  metadata.FOREIGN_KEY,
		Field: fullField(),
		Ref:   &metadata.Field{Name: "id", Type: metadata.ULIDField, Collection: refID},
	}
}

func fullField() *metadata.Field {
	return &metadata.Field{Name: "employer", Type: metadata.ULIDField, Collection: collectionID}
}

func fullReply() *api.Reply {
	return &api.Reply{
		Success:     true,
		Error:       "could not validate the request",
		ErrorDetail: api.ErrorDetail{fullDetailError(), {Field: "mime", Error: "unknown mime type"}},
	}
}

func fullDetailError() *api.DetailError {
	return &api.DetailError{Field: "name", Error: "name is required"}
}

func fullStatusReply() *api.StatusReply {
	return &api.StatusReply{Status: "ok", Uptime: "72h3m0.5s", Version: "0.6.0-alpha.2"}
}

func fullAuthenticateRequest() *api.AuthenticateRequest {
	return &api.AuthenticateRequest{Username: "ada", Password: "lovelace analytical engine"}
}

func fullAuthenticateReply() *api.AuthenticateReply {
	return &api.AuthenticateReply{
		Token:   "eyJhbGciOiJNTC1EU0EtNDQiLCJ0eXAiOiJKV1QiLCJraWQiOiIwMUpaOFYwUTFSMlMzVDRWNVc2WDdZOFo5MCJ9.e30.c2ln",
		Expires: time.Date(2025, time.October, 31, 18, 21, 32, 0, time.UTC),
	}
}

func fullUser() *api.User {
	return &api.User{ID: clientID, Username: "ada", Created: created, Modified: modified}
}

func fullStreamStatus() *api.StreamStatus {
	return &api.StreamStatus{Code: 500, Message: "internal server error", Count: 3}
}

//============================================================================
// Values with only the required fields set
//============================================================================

func requiredMetadata() *metadata.Metadata {
	return &metadata.Metadata{
		ObjectID:     objectID,
		CollectionID: collectionID,
		Version:      requiredVersion(),
		MIME:         "application/json",
		Owner:        ownerID,
		Group:        groupID,
		Permissions:  0o64,
		Flags:        0x01,
		Created:      created,
		Modified:     created,
	}
}

func requiredVersion() *metadata.Version {
	return &metadata.Version{
		Scalar:  lamport.Scalar{PID: 8, VID: 1},
		Region:  region.LKE_US_EAST_1A,
		Created: created,
	}
}

func requiredPublisher() *metadata.Publisher {
	return &metadata.Publisher{
		PublisherID: publisherID,
		ClientID:    clientID,
		IPAddress:   net.ParseIP("2001:db8::1"),
	}
}

func requiredEncryption() *metadata.Encryption {
	return &metadata.Encryption{EncryptionAlgorithm: metadata.AES256_GCM}
}

func requiredCompression() *metadata.Compression {
	return &metadata.Compression{Algorithm: metadata.BROTLI}
}

func requiredDatabase() *metadata.Database {
	return &metadata.Database{
		ID:       databaseID,
		Name:     "reef",
		Version:  &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 1}, Region: region.LKE_US_EAST_1A, Created: created},
		Owner:    ownerID,
		Group:    groupID,
		Created:  created,
		Modified: created,
	}
}

func requiredPeer() *metadata.Peer {
	return &metadata.Peer{
		PID:      8,
		Name:     "honu-a",
		Region:   region.LKE_US_EAST_1A,
		Version:  &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 1}, Region: region.LKE_US_EAST_1A, Created: created},
		Created:  created,
		Modified: created,
	}
}

func requiredCollection() *metadata.Collection {
	return &metadata.Collection{
		ID:       collectionID,
		Name:     "people",
		Version:  &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 1}, Region: region.LKE_US_EAST_1A, Created: created},
		Owner:    ownerID,
		Group:    groupID,
		Created:  created,
		Modified: created,
	}
}
