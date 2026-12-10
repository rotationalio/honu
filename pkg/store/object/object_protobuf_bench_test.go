package object_test

// Benchmarks the protocol buffers serialization of objects for comparison with lani
// and gob (see object_bench_test.go). This file and the generated protocol buffers
// code in object_pb_test.go are the only code in this package that requires the
// protobuf dependency, so both are commented out. To run the benchmark, uncomment both
// files (and the equivalent files in pkg/metadata) and run go mod tidy; do not commit
// the protobuf dependency. See testdata/object_bench.proto to regenerate
// object_pb_test.go.

// import (
// 	"testing"

// 	"github.com/stretchr/testify/require"
// 	"go.rtnl.ai/honu/pkg/metadata"
// 	"go.rtnl.ai/honu/pkg/store/object"
// 	"google.golang.org/protobuf/proto"
// 	"google.golang.org/protobuf/types/known/timestamppb"
// )

// func BenchmarkObjectProtobuf(b *testing.B) {
// 	benchObjects(b, func(pool *objectPool) objectCodec {
// 		objs := make([]*PBObject, len(pool.meta))
// 		for i := range objs {
// 			objs[i] = &PBObject{StorageVersion: uint32(object.StorageVersion), Data: pool.data[i], Metadata: newPBMetadata(pool.meta[i])}
// 		}

// 		return objectCodec{
// 			encode: func(i int) ([]byte, error) {
// 				return proto.Marshal(objs[i])
// 			},
// 			decode: func(data []byte) error {
// 				return proto.Unmarshal(data, &PBObject{})
// 			},
// 			verify: func(b *testing.B, i int, data []byte) {
// 				obj := &PBObject{}
// 				require.NoError(b, proto.Unmarshal(data, obj), "could not deserialize object %d", i)
// 				require.True(b, proto.Equal(objs[i], obj), "expected object %d to round trip", i)
// 			},
// 		}
// 	})
// }

// // Converts the metadata into its protocol buffers equivalent.
// func newPBMetadata(m *metadata.Metadata) *PBMetadata {
// 	out := &PBMetadata{
// 		ObjectId:     m.ObjectID[:],
// 		CollectionId: m.CollectionID[:],
// 		Mime:         m.MIME,
// 		Owner:        m.Owner[:],
// 		Group:        m.Group[:],
// 		Permissions:  uint32(m.Permissions),
// 		Flags:        uint32(m.Flags),
// 		Created:      timestamppb.New(m.Created),
// 		Modified:     timestamppb.New(m.Modified),
// 	}

// 	if v := m.Version; v != nil {
// 		out.Version = &PBVersion{
// 			Scalar:    &PBScalar{Pid: v.Scalar.PID, Vid: v.Scalar.VID},
// 			Region:    uint32(v.Region),
// 			Tombstone: v.Tombstone,
// 			Created:   timestamppb.New(v.Created),
// 		}
// 		if v.Parent != nil {
// 			out.Version.Parent = &PBScalar{Pid: v.Parent.PID, Vid: v.Parent.VID}
// 		}
// 	}

// 	if s := m.Schema; s != nil {
// 		out.Schema = &PBSchemaVersion{Name: s.Name, Major: s.Major, Minor: s.Minor, Patch: s.Patch}
// 	}

// 	for _, ac := range m.ACL {
// 		out.Acl = append(out.Acl, &PBAccessControl{ClientId: ac.ClientID[:], Permissions: uint32(ac.Permissions)})
// 	}

// 	for _, r := range m.WriteRegions {
// 		out.WriteRegions = append(out.WriteRegions, uint32(r))
// 	}

// 	if p := m.Publisher; p != nil {
// 		out.Publisher = &PBPublisher{PublisherId: p.PublisherID[:], ClientId: p.ClientID[:], Ipaddress: p.IPAddress, UserAgent: p.UserAgent}
// 	}

// 	if e := m.Encryption; e != nil {
// 		out.Encryption = &PBEncryption{
// 			PublicKeyId:         e.PublicKeyID,
// 			EncryptionKey:       e.EncryptionKey,
// 			HmacSecret:          e.HMACSecret,
// 			Signature:           e.Signature,
// 			SealingAlgorithm:    uint32(e.SealingAlgorithm),
// 			EncryptionAlgorithm: uint32(e.EncryptionAlgorithm),
// 			SignatureAlgorithm:  uint32(e.SignatureAlgorithm),
// 		}
// 	}

// 	if c := m.Compression; c != nil {
// 		out.Compression = &PBCompression{Algorithm: uint32(c.Algorithm), Level: c.Level}
// 	}

// 	return out
// }
