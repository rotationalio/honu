package metadata_test

// Benchmarks the protocol buffers serialization of the metadata fixture for comparison
// with lani and gob (see metadata_bench_test.go). This file and the generated protocol
// buffers code in metadata_pb_test.go are the only code that requires the protobuf
// dependency, so both are commented out. To run the benchmark, uncomment both files
// and run go mod tidy; do not commit the protobuf dependency. See
// testdata/metadata_bench.proto to regenerate metadata_pb_test.go.

// import (
// 	"bytes"
// 	"io"
// 	"testing"

// 	"github.com/stretchr/testify/require"
// 	"go.rtnl.ai/honu/pkg/metadata"
// 	"google.golang.org/protobuf/encoding/protodelim"
// 	"google.golang.org/protobuf/proto"
// 	"google.golang.org/protobuf/types/known/timestamppb"
// )

// func BenchmarkMetadataProtobuf(b *testing.B) {
// 	meta := newPBMetadata(benchMetadata(b))

// 	data, err := proto.Marshal(meta)
// 	require.NoError(b, err, "could not marshal the metadata fixture with protocol buffers")

// 	// Ensure that the serialization being benchmarked round trips the fixture.
// 	cmp := &PBMetadata{}
// 	require.NoError(b, proto.Unmarshal(data, cmp), "could not unmarshal the metadata fixture with protocol buffers")
// 	require.True(b, proto.Equal(meta, cmp), "expected the protocol buffers metadata fixture to round trip")

// 	// A value in a stream is prefixed by its size as a uvarint, like a lani frame.
// 	var frame bytes.Buffer
// 	_, err = protodelim.MarshalTo(&frame, meta)
// 	require.NoError(b, err, "could not write the metadata fixture as a delimited message")
// 	streamed := frame.Len()

// 	b.Run("Marshal", func(b *testing.B) {
// 		b.ReportAllocs()
// 		b.SetBytes(int64(len(data)))
// 		for b.Loop() {
// 			if _, err := proto.Marshal(meta); err != nil {
// 				b.Fatal(err)
// 			}
// 		}
// 		b.ReportMetric(float64(len(data)), "bytes/msg")
// 	})

// 	b.Run("Unmarshal", func(b *testing.B) {
// 		b.ReportAllocs()
// 		b.SetBytes(int64(len(data)))
// 		for b.Loop() {
// 			if err := proto.Unmarshal(data, &PBMetadata{}); err != nil {
// 				b.Fatal(err)
// 			}
// 		}
// 		b.ReportMetric(float64(len(data)), "bytes/msg")
// 	})

// 	b.Run("WriteTo", func(b *testing.B) {
// 		var buf bytes.Buffer
// 		b.ReportAllocs()
// 		b.SetBytes(int64(streamed))
// 		for b.Loop() {
// 			buf.Reset()
// 			if _, err := protodelim.MarshalTo(&buf, meta); err != nil {
// 				b.Fatal(err)
// 			}
// 		}
// 		b.ReportMetric(float64(streamed), "bytes/msg")
// 	})

// 	b.Run("ReadFrom", func(b *testing.B) {
// 		stream := benchStream(b, func(w io.Writer) error {
// 			_, err := protodelim.MarshalTo(w, meta)
// 			return err
// 		})

// 		r := bytes.NewReader(nil)
// 		b.ReportAllocs()
// 		b.SetBytes(int64(streamed))
// 		benchReadStream(b, func() { r.Reset(stream) }, func() error {
// 			return protodelim.UnmarshalFrom(r, &PBMetadata{})
// 		})
// 		b.ReportMetric(float64(streamed), "bytes/msg")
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
