package golden

import (
	"time"

	"github.com/tinylib/msgp/msgp"
	api "go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	lani "go.rtnl.ai/honu/pkg/lani/golden"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// Returns the vectors whose values are those of the lani golden vectors of the same
// names, so that both encodings are tested with the same values. The lani vectors of
// object metadata are left out, since it has no msgpack encoding.
func sharedVectors() ([]Vector, error) {
	shared := []struct {
		name        string
		description string
	}{
		{"Version-full", "a version with every field set: the scalar and the parent are nested maps, and the region is its code"},
		{"Version-required", "a version without a parent, which is left out"},
		{"Scalar-full", "a lamport scalar: a map of the PID and the VID"},
		{"SchemaVersion-full", "a schema version: the name and the major, minor, and patch versions"},
		{"AccessControl-full", "an access control entry: the client ID is 16 bytes of binary"},
		{"Publisher-full", "a publisher with every field set: the IP address is the 4 bytes of an IPv4 address"},
		{"Publisher-required", "a publisher without a user agent, with the 16 bytes of an IPv6 address"},
		{"Encryption-full", "encryption with every field set: keys are binary and algorithms are their codes"},
		{"Encryption-required", "encryption with only the encryption algorithm set"},
		{"Compression-full", "compression with every field set: the level is a signed integer"},
		{"Compression-required", "compression with only the algorithm set"},
		{"Database-full", "a database with every field set: times are extension type 5"},
		{"Database-required", "a database with only its required fields set"},
		{"Peer-full", "a peer with every field set: the addresses are an array of strings"},
		{"Peer-required", "a peer with only its required fields set"},
		{"Collection-full", "a collection with every field set: lists are arrays of nested maps"},
		{"Collection-required", "a collection with only its required fields set"},
		{"Index-full", "an index with every field set: the type is its code and the fields are nested maps"},
		{"Field-full", "an indexed field: the name, the type as its code, and the collection ID"},
		{"Reply-full", "a reply with every field set: the detail errors are an array of maps"},
		{"Reply-required", "a successful reply with only its required field set"},
		{"DetailError-full", "a detail error: the field and the error"},
		{"StatusReply-full", "a status reply with every field set"},
		{"StatusReply-required", "a status reply with only its required field set"},
		{"AuthenticateRequest-full", "an authentication request: the username and the password"},
		{"AuthenticateReply-full", "an authentication reply: the token and the expiry time"},
		{"User-full", "a user with every field set: the ID is 16 bytes of binary"},
		{"CreateUserRequest-full", "a request to create a user: the username and the password"},
		{"ChangePasswordRequest-full", "a request to change a password: the new password"},
		{"CountReply-full", "a count reply: the count as an unsigned integer"},
		{"RestoreRequest-full", "a restore request: the version to restore as a string"},
		{"StreamStatus-full", "a stream status with every field set: the code is a signed integer"},
		{"StreamStatus-required", "a stream status without a message"},
	}

	values := make(map[string]any)
	for _, v := range lani.Vectors() {
		values[v.Name] = v.Value
	}

	vectors := make([]Vector, 0, len(shared))
	for _, s := range shared {
		value, ok := values[s.name].(msgp.Marshaler)
		if !ok {
			return nil, errors.Fmt("%w: %q", ErrMissingValue, s.name)
		}
		vectors = append(vectors, Vector{Name: s.name, Description: s.description, Value: value})
	}
	return vectors, nil
}

// Returns a vector of the zero value of every type, which shows the fields that are
// always written and the encodings of nil pointers, zero times, and zero ULIDs.
func zeroVectors() []Vector {
	return []Vector{
		{"Scalar-zero", "the zero scalar", &lamport.Scalar{}},
		{"Version-zero", "the zero version: its region code is 0 and its parent and creation time are left out", &metadata.Version{}},
		{"SchemaVersion-zero", "the zero schema version", &metadata.SchemaVersion{}},
		{"AccessControl-zero", "a zero ULID is 16 zero bytes", &metadata.AccessControl{}},
		{"Publisher-zero", "a nil IP address is empty binary", &metadata.Publisher{}},
		{"Encryption-zero", "plaintext is written as the encryption algorithm, but the other algorithms are left out", &metadata.Encryption{}},
		{"Compression-zero", "no compression: the level is left out", &metadata.Compression{}},
		{"Field-zero", "the zero field: its collection is a zero ULID", &metadata.Field{}},
		{"Index-zero", "nil fields are written as nil", &metadata.Index{}},
		{"Collection-zero", "a collection without a version writes nil; its empty fields and zero times are left out", &metadata.Collection{}},
		{"Database-zero", "a database without a version writes nil; its empty fields and zero times are left out", &metadata.Database{}},
		{"Peer-zero", "a peer without a version writes nil; its empty fields and zero times are left out", &metadata.Peer{}},
		{"Reply-zero", "a failed reply without an error", &api.Reply{}},
		{"DetailError-zero", "a detail error with empty strings", &api.DetailError{}},
		{"StatusReply-zero", "a status reply with an empty status", &api.StatusReply{}},
		{"CountReply-zero", "a count of zero", &api.CountReply{}},
		{"RestoreRequest-zero", "an empty version", &api.RestoreRequest{}},
		{"StreamStatus-zero", "a zero code and count", &api.StreamStatus{}},
		{"AuthenticateRequest-zero", "an empty username and password", &api.AuthenticateRequest{}},
		{"AuthenticateReply-zero", "the zero time is written as a time, not left out", &api.AuthenticateReply{}},
		{"User-zero", "a zero ULID is 16 zero bytes; the zero times are left out", &api.User{}},
		{"CreateUserRequest-zero", "an empty username and password", &api.CreateUserRequest{}},
		{"ChangePasswordRequest-zero", "an empty password", &api.ChangePasswordRequest{}},
	}
}

// Returns the other cases that are particular to msgpack.
func edgeVectors() []Vector {
	collectionID := ulid.MustParse("01JZ8V2C6D9F3H5J7K1M4N8P0Q")

	return []Vector{
		{
			"Version-before-epoch",
			"a time before 1970 has negative seconds and positive nanoseconds",
			&metadata.Version{
				Scalar:  lamport.Scalar{PID: 1, VID: 1},
				Region:  region.DEVELOPMENT,
				Created: time.Date(1969, time.December, 31, 23, 59, 59, 5, time.UTC),
			},
		},
		{
			"Version-zero-parent",
			"a parent that is the zero scalar is written, unlike a nil parent",
			&metadata.Version{Scalar: lamport.Scalar{PID: 1, VID: 1}, Parent: &lamport.Scalar{}},
		},
		{
			"Compression-int16-level",
			"a level too small for one byte is a signed 16 bit integer",
			&metadata.Compression{Algorithm: metadata.ZSTD, Level: -1000},
		},
		{
			"Index-without-ref",
			"a unique index has a field and a nil reference",
			&metadata.Index{
				ID:    ulid.MustParse("01JZ8V3N4P5Q6R7S8T9V0W1X2Y"),
				Name:  "people_email",
				Type:  metadata.UNIQUE,
				Field: &metadata.Field{Name: "email", Type: metadata.StringField, Collection: collectionID},
			},
		},
		{
			"Collection-empty-lists",
			"empty lists are left out, as nil lists are",
			&metadata.Collection{ACL: metadata.AccessList{}, WriteRegions: metadata.RegionList{}, Indexes: metadata.IndexList{}},
		},
		{
			"Database-empty-lists",
			"empty lists are left out, as nil lists are",
			&metadata.Database{ACL: metadata.AccessList{}, WriteRegions: metadata.RegionList{}},
		},
		{
			"Peer-empty-addresses",
			"an empty list of addresses is left out, as a nil list is",
			&metadata.Peer{Addresses: metadata.AddressList{}},
		},
		{
			"Encryption-empty-bytes",
			"empty keys and signatures are left out, as nil ones are",
			&metadata.Encryption{EncryptionKey: metadata.Bytes{}, HMACSecret: metadata.Bytes{}, Signature: metadata.Bytes{}},
		},
		{
			"Reply-empty-errors",
			"an empty list of detail errors is left out, as a nil list is",
			&api.Reply{ErrorDetail: api.ErrorDetail{}},
		},
	}
}
