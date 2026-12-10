package object_test

import (
	"bytes"
	"encoding/base64"
	"encoding/gob"
	"fmt"
	"math/rand/v2"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/region"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

//===========================================================================
// Object Serialization Benchmarks
//===========================================================================

// These benchmarks compare serializing an object (its storage version, data, and
// metadata) with lani, as object.Marshal stores it, against gob, msgpack, and protocol
// buffers (in object_protobuf_bench_test.go). Each object is serialized on its own, as
// it is when it is stored under its key.
//
// Every format serializes the same pool of random objects for each size, generated
// from a fixed seed so that the results can be compared between runs. Gob, msgpack,
// and protocol buffers serialize mirror types (see mirror_test.go) that are converted
// from the pool before the benchmark starts.
//
// Decoding an object with lani does not copy its data: object.Data returns a slice of
// the stored object. The other formats copy the data into the decoded value, so their
// decode times grow with the size of the data and lani's do not.

// Size is the range of the size of the data of the objects in a benchmark pool.
type Size uint8

const (
	Small  Size = iota // 0.5 to 4.5 KiB
	Medium             // 8 to 40 KiB
	Large              // 64 to 320 KiB
	XLarge             // 1 to 5 MiB
)

var sizes = []Size{Small, Medium, Large, XLarge}

func (s Size) String() string {
	switch s {
	case Small:
		return "Small"
	case Medium:
		return "Medium"
	case Large:
		return "Large"
	case XLarge:
		return "XLarge"
	default:
		return fmt.Sprintf("Size(%d)", uint8(s))
	}
}

// An objectCodec serializes the objects of a pool in one format.
type objectCodec struct {
	// Serializes the ith object of the pool.
	encode func(i int) ([]byte, error)

	// Deserializes an object that was serialized by encode.
	decode func(data []byte) error

	// Fails the benchmark if data does not deserialize to the ith object of the pool.
	verify func(b *testing.B, i int, data []byte)
}

// Runs the Encode and Decode benchmarks of a format for every size of object. The
// codec is created from the pool of objects of each size before its benchmarks run.
// Every object is verified to round trip before it is benchmarked. The bytes/obj
// metric and the throughput are computed from the mean size of a serialized object.
func benchObjects(b *testing.B, newCodec func(*objectPool) objectCodec) {
	for _, size := range sizes {
		b.Run(size.String(), func(b *testing.B) {
			pool := objectPoolOf(b, size)
			codec := newCodec(pool)

			encoded := make([][]byte, len(pool.meta))
			total := 0
			for i := range encoded {
				var err error
				encoded[i], err = codec.encode(i)
				require.NoError(b, err, "could not serialize object %d", i)
				codec.verify(b, i, encoded[i])
				total += len(encoded[i])
			}
			mean := total / len(encoded)

			b.Run("Encode", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(mean))
				for i := 0; b.Loop(); i++ {
					if _, err := codec.encode(i % len(encoded)); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(mean), "bytes/obj")
			})

			b.Run("Decode", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(mean))
				for i := 0; b.Loop(); i++ {
					if err := codec.decode(encoded[i%len(encoded)]); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(mean), "bytes/obj")
			})
		})
	}
}

func BenchmarkObjectLani(b *testing.B) {
	benchObjects(b, func(pool *objectPool) objectCodec {
		return objectCodec{
			encode: func(i int) ([]byte, error) {
				return object.Marshal(pool.meta[i], pool.data[i])
			},
			decode: func(data []byte) error {
				obj := object.Object(data)
				if _, err := obj.Metadata(); err != nil {
					return err
				}
				_, err := obj.Data()
				return err
			},
			verify: func(b *testing.B, i int, data []byte) {
				obj := object.Object(data)
				meta, err := obj.Metadata()
				require.NoError(b, err, "could not deserialize the metadata of object %d", i)
				require.Equal(b, pool.meta[i], meta, "expected the metadata of object %d to round trip", i)

				odata, err := obj.Data()
				require.NoError(b, err, "could not deserialize the data of object %d", i)
				require.Equal(b, pool.data[i], odata, "expected the data of object %d to round trip", i)
			},
		}
	})
}

func BenchmarkObjectGob(b *testing.B) {
	benchObjects(b, func(pool *objectPool) objectCodec {
		objs := make([]*plainObject, len(pool.meta))
		for i := range objs {
			objs[i] = &plainObject{StorageVersion: object.StorageVersion, Data: pool.data[i], Metadata: newPlainMetadata(pool.meta[i])}
		}

		// Each object is encoded on its own, so it includes the gob type definitions.
		return objectCodec{
			encode: func(i int) ([]byte, error) {
				var buf bytes.Buffer
				if err := gob.NewEncoder(&buf).Encode(objs[i]); err != nil {
					return nil, err
				}
				return buf.Bytes(), nil
			},
			decode: func(data []byte) error {
				return gob.NewDecoder(bytes.NewReader(data)).Decode(&plainObject{})
			},
			verify: func(b *testing.B, i int, data []byte) {
				obj := &plainObject{}
				require.NoError(b, gob.NewDecoder(bytes.NewReader(data)).Decode(obj), "could not deserialize object %d", i)
				require.Equal(b, objs[i], obj, "expected object %d to round trip", i)
			},
		}
	})
}

//===========================================================================
// Random Object Pools
//===========================================================================

// An objectPool holds the metadata and data of the random objects that are serialized
// by the benchmarks of one size of object.
type objectPool struct {
	meta []*metadata.Metadata
	data [][]byte
}

// The pools are cached so that every format serializes the same objects without
// generating them again.
var objectPools = make(map[Size]*objectPool)

// Returns the pool of objects of the specified size. Pools of larger objects hold
// fewer objects to limit the memory that the benchmarks use.
func objectPoolOf(b *testing.B, size Size) *objectPool {
	b.Helper()
	if pool, ok := objectPools[size]; ok {
		return pool
	}

	n := 256
	switch size {
	case Large:
		n = 64
	case XLarge:
		n = 16
	}

	gen := newObjectGenerator(uint64(size))
	pool := &objectPool{meta: make([]*metadata.Metadata, n), data: make([][]byte, n)}
	for i := range n {
		pool.meta[i], pool.data[i] = gen.object(size)
	}

	objectPools[size] = pool
	return pool
}

// An objectGenerator generates random objects from a seed, so the same seed always
// generates the same objects.
type objectGenerator struct {
	src     *rand.ChaCha8
	rng     *rand.Rand
	regions []region.Region
}

// The timestamps of generated objects are within a year of this time.
var generatorEpoch = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

func newObjectGenerator(seed uint64) *objectGenerator {
	var key [32]byte
	key[0] = byte(seed)
	src := rand.NewChaCha8(key)

	// region.List iterates over a map, so it is sorted to be deterministic.
	regions := region.List()
	slices.Sort(regions)

	return &objectGenerator{src: src, rng: rand.New(src), regions: regions}
}

func (g *objectGenerator) object(size Size) (*metadata.Metadata, []byte) {
	meta := &metadata.Metadata{
		ObjectID:     g.ulid(),
		CollectionID: g.ulid(),
		Version:      g.version(),
		Schema:       g.schema(),
		MIME:         "application/random",
		Owner:        g.ulid(),
		Group:        g.ulid(),
		Permissions:  g.uint8(),
		ACL:          g.acl(),
		WriteRegions: g.writeRegions(),
		Publisher:    g.publisher(),
		Encryption:   g.encryption(),
		Compression:  g.compression(),
		Flags:        g.uint8(),
		Created:      g.time(),
		Modified:     g.time(),
	}

	return meta, g.bytes(g.dataSize(size))
}

// Returns true with the probability p.
func (g *objectGenerator) chance(p float32) bool {
	return g.rng.Float32() < p
}

func (g *objectGenerator) version() *metadata.Version {
	vers := &metadata.Version{
		Scalar:    lamport.Scalar{PID: g.rng.Uint32(), VID: g.rng.Uint64()},
		Region:    g.region(),
		Tombstone: g.chance(0.25),
		Created:   g.time(),
	}

	if g.chance(0.9) {
		vers.Parent = &lamport.Scalar{PID: g.rng.Uint32(), VID: g.rng.Uint64()}
	}

	return vers
}

func (g *objectGenerator) schema() *metadata.SchemaVersion {
	if g.chance(0.1) {
		return nil
	}

	return &metadata.SchemaVersion{
		Name:  "RandomSchema",
		Major: g.rng.Uint32(),
		Minor: g.rng.Uint32(),
		Patch: g.rng.Uint32(),
	}
}

func (g *objectGenerator) acl() []*metadata.AccessControl {
	if g.chance(0.1) {
		return nil
	}

	acl := make([]*metadata.AccessControl, g.rng.IntN(64)+1)
	for i := range acl {
		acl[i] = &metadata.AccessControl{ClientID: g.ulid(), Permissions: g.uint8()}
	}
	return acl
}

func (g *objectGenerator) writeRegions() region.Regions {
	if g.chance(0.1) {
		return nil
	}

	regions := make(region.Regions, g.rng.IntN(9)+1)
	for i := range regions {
		regions[i] = g.region()
	}
	return regions
}

func (g *objectGenerator) region() region.Region {
	return g.regions[g.rng.IntN(len(g.regions))]
}

func (g *objectGenerator) publisher() *metadata.Publisher {
	if g.chance(0.1) {
		return nil
	}

	return &metadata.Publisher{
		PublisherID: g.ulid(),
		ClientID:    g.ulid(),
		IPAddress:   net.IPv4(g.uint8(), g.uint8(), g.uint8(), g.uint8()),
		UserAgent:   "Random User Agent v1",
	}
}

func (g *objectGenerator) encryption() *metadata.Encryption {
	if g.chance(0.1) {
		return nil
	}

	algs := []metadata.EncryptionAlgorithm{
		metadata.Plaintext, metadata.AES128_GCM, metadata.AES192_GCM, metadata.AES256_GCM,
	}

	enc := &metadata.Encryption{EncryptionAlgorithm: algs[g.rng.IntN(len(algs))]}
	if enc.EncryptionAlgorithm == metadata.Plaintext {
		return enc
	}

	enc.SealingAlgorithm = metadata.RSA_OEAP_SHA512
	enc.SignatureAlgorithm = metadata.HMAC_SHA256
	enc.PublicKeyID = base64.RawStdEncoding.EncodeToString(g.bytes(16))
	enc.EncryptionKey = g.bytes(32)
	enc.HMACSecret = g.bytes(32)
	enc.Signature = g.bytes(256)
	return enc
}

func (g *objectGenerator) compression() *metadata.Compression {
	if g.chance(0.1) {
		return nil
	}

	algs := []metadata.CompressionAlgorithm{
		metadata.None, metadata.GZIP, metadata.COMPRESS, metadata.DEFLATE, metadata.BROTLI,
	}

	cmp := &metadata.Compression{Algorithm: algs[g.rng.IntN(len(algs))]}
	if cmp.Algorithm == metadata.GZIP || cmp.Algorithm == metadata.COMPRESS {
		cmp.Level = g.rng.Int64N(9) + 1
	}
	return cmp
}

func (g *objectGenerator) ulid() ulid.ULID {
	return ulid.MustNew(g.rng.Uint64N(ulid.MaxTime()), g.src)
}

func (g *objectGenerator) uint8() uint8 {
	return uint8(g.rng.Uint32())
}

// Returns a UTC time within a year of the generator epoch, since lani decodes times
// in UTC.
func (g *objectGenerator) time() time.Time {
	const year = int64(365 * 24 * time.Hour)
	return generatorEpoch.Add(time.Duration(g.rng.Int64N(2*year) - year))
}

func (g *objectGenerator) bytes(n int) []byte {
	buf := make([]byte, n)
	g.src.Read(buf)
	return buf
}

func (g *objectGenerator) dataSize(size Size) int {
	switch size {
	case Small:
		return g.rng.IntN(4096) + 512
	case Medium:
		return g.rng.IntN(32768) + 8192
	case Large:
		return g.rng.IntN(262144) + 65536
	case XLarge:
		return g.rng.IntN(4194304) + 1048576
	default:
		panic(fmt.Errorf("unknown size %s", size))
	}
}

func BenchmarkObjectMsgpack(b *testing.B) {
	benchObjects(b, func(pool *objectPool) objectCodec {
		objs := make([]*plainObject, len(pool.meta))
		for i := range objs {
			objs[i] = &plainObject{StorageVersion: object.StorageVersion, Data: pool.data[i], Metadata: newPlainMetadata(pool.meta[i])}
		}

		return objectCodec{
			encode: func(i int) ([]byte, error) {
				return objs[i].MarshalMsg(nil)
			},
			decode: func(data []byte) error {
				_, err := (&plainObject{}).UnmarshalMsg(data)
				return err
			},
			verify: func(b *testing.B, i int, data []byte) {
				obj := &plainObject{}
				rest, err := obj.UnmarshalMsg(data)
				require.NoError(b, err, "could not deserialize object %d", i)
				require.Empty(b, rest, "expected object %d to be deserialized completely", i)
				require.Equal(b, objs[i], obj.utc(), "expected object %d to round trip", i)
			},
		}
	})
}
