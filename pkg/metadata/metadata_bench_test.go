package metadata_test

import (
	"bytes"
	"encoding/gob"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/metadata"
)

//===========================================================================
// Metadata Serialization Benchmarks
//===========================================================================

// These benchmarks compare the lani encoding of the metadata fixture with gob, msgpack,
// and protocol buffers (in metadata_protobuf_bench_test.go) in two modes:
//
//   - Marshal/Unmarshal: each value is serialized independently to or from a byte
//     slice, e.g. to store it as the value of a key.
//   - WriteTo/ReadFrom: values are written to or read from a stream one after the
//     other, e.g. to send them over a network connection.
//
// Every benchmark reports the size of a serialized value as bytes/msg. Gob, msgpack,
// and protocol buffers serialize mirror types (see mirror_test.go) that are converted
// from the fixture before the benchmark starts.

// The number of values in the stream that the ReadFrom benchmarks read from; when all
// of the values have been read the stream is reset with the timer stopped.
const benchStreamLength = 1024

// Loads the metadata fixture that every serialization benchmark serializes.
func benchMetadata(b *testing.B) *metadata.Metadata {
	b.Helper()
	meta := &metadata.Metadata{}
	loadFixture(b, "metadata.json", meta)
	return meta
}

// Creates a stream of benchStreamLength values, each written by write.
func benchStream(b *testing.B, write func(io.Writer) error) []byte {
	b.Helper()
	var buf bytes.Buffer
	for range benchStreamLength {
		require.NoError(b, write(&buf), "could not write a value to the benchmark stream")
	}
	return buf.Bytes()
}

// Runs a ReadFrom benchmark: read decodes the next value from the stream and reset
// starts reading the stream again from its first value. Reset is called before the
// first read and whenever all of the values in the stream have been read.
func benchReadStream(b *testing.B, reset func(), read func() error) {
	b.Helper()
	reset()
	for i := 0; i < b.N; i++ {
		if i > 0 && i%benchStreamLength == 0 {
			b.StopTimer()
			reset()
			b.StartTimer()
		}

		if err := read(); err != nil {
			b.Fatalf("could not read value %d from the stream: %v", i, err)
		}
	}
}

func BenchmarkMetadataLani(b *testing.B) {
	meta := benchMetadata(b)

	data, err := meta.MarshalBinary()
	require.NoError(b, err, "could not marshal the metadata fixture")

	// Ensure that the serialization being benchmarked round trips the fixture.
	cmp := &metadata.Metadata{}
	require.NoError(b, cmp.UnmarshalBinary(data), "could not unmarshal the metadata fixture")
	require.Equal(b, meta, cmp, "expected the metadata fixture to round trip")

	size := float64(len(data))

	b.Run("Marshal", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			if _, err := meta.MarshalBinary(); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(size, "bytes/msg")
	})

	b.Run("Unmarshal", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			out := &metadata.Metadata{}
			if err := out.UnmarshalBinary(data); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(size, "bytes/msg")
	})

	b.Run("WriteTo", func(b *testing.B) {
		var buf bytes.Buffer
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			buf.Reset()
			if _, err := meta.WriteTo(&buf); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(size, "bytes/msg")
	})

	b.Run("ReadFrom", func(b *testing.B) {
		stream := benchStream(b, func(w io.Writer) error {
			_, err := meta.WriteTo(w)
			return err
		})

		r := bytes.NewReader(nil)
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		benchReadStream(b, func() { r.Reset(stream) }, func() error {
			_, err := (&metadata.Metadata{}).ReadFrom(r)
			return err
		})
		b.ReportMetric(size, "bytes/msg")
	})
}

func BenchmarkMetadataGob(b *testing.B) {
	meta := newPlainMetadata(benchMetadata(b))

	// A gob encoder sends the definition of a type before the first value of that
	// type, so a single serialized value includes the type definitions...
	var single bytes.Buffer
	require.NoError(b, gob.NewEncoder(&single).Encode(meta), "could not encode the metadata fixture with gob")
	data := single.Bytes()

	// ...whereas a value in a stream only includes them if it is the first value.
	var stream bytes.Buffer
	enc := gob.NewEncoder(&stream)
	require.NoError(b, enc.Encode(meta), "could not encode the first value of the gob stream")
	first := stream.Len()
	require.NoError(b, enc.Encode(meta), "could not encode the second value of the gob stream")
	streamed := stream.Len() - first

	// Ensure that the serialization being benchmarked round trips the fixture.
	cmp := &plainMetadata{}
	require.NoError(b, gob.NewDecoder(bytes.NewReader(data)).Decode(cmp), "could not decode the metadata fixture with gob")
	require.Equal(b, meta, cmp, "expected the gob metadata fixture to round trip")

	b.Run("Marshal", func(b *testing.B) {
		var buf bytes.Buffer
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			buf.Reset()
			if err := gob.NewEncoder(&buf).Encode(meta); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(len(data)), "bytes/msg")
	})

	b.Run("Unmarshal", func(b *testing.B) {
		r := bytes.NewReader(nil)
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			r.Reset(data)
			if err := gob.NewDecoder(r).Decode(&plainMetadata{}); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(len(data)), "bytes/msg")
	})

	b.Run("WriteTo", func(b *testing.B) {
		var buf bytes.Buffer
		enc := gob.NewEncoder(&buf)
		b.ReportAllocs()
		b.SetBytes(int64(streamed))
		for b.Loop() {
			buf.Reset()
			if err := enc.Encode(meta); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(streamed), "bytes/msg")
	})

	b.Run("ReadFrom", func(b *testing.B) {
		// A single encoder writes the stream so that the type definitions are only
		// sent once; a new decoder must read them when the stream is reset.
		var enc *gob.Encoder
		stream := benchStream(b, func(w io.Writer) error {
			if enc == nil {
				enc = gob.NewEncoder(w)
			}
			return enc.Encode(meta)
		})

		var (
			r   = bytes.NewReader(nil)
			dec *gob.Decoder
		)

		b.ReportAllocs()
		b.SetBytes(int64(streamed))
		benchReadStream(b, func() { r.Reset(stream); dec = gob.NewDecoder(r) }, func() error {
			return dec.Decode(&plainMetadata{})
		})
		b.ReportMetric(float64(streamed), "bytes/msg")
	})
}

func BenchmarkMetadataMsgpack(b *testing.B) {
	meta := newPlainMetadata(benchMetadata(b))

	data, err := meta.MarshalMsg(nil)
	require.NoError(b, err, "could not marshal the metadata fixture with msgpack")

	// Ensure that the serialization being benchmarked round trips the fixture.
	cmp := &plainMetadata{}
	rest, err := cmp.UnmarshalMsg(data)
	require.NoError(b, err, "could not unmarshal the metadata fixture with msgpack")
	require.Empty(b, rest, "expected the msgpack metadata fixture to be unmarshaled completely")
	require.Equal(b, meta, cmp.utc(), "expected the msgpack metadata fixture to round trip")

	// Msgpack values are self delimiting, so a value in a stream is the same size.
	size := float64(len(data))

	b.Run("Marshal", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			if _, err := meta.MarshalMsg(nil); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(size, "bytes/msg")
	})

	b.Run("Unmarshal", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			if _, err := (&plainMetadata{}).UnmarshalMsg(data); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(size, "bytes/msg")
	})

	b.Run("WriteTo", func(b *testing.B) {
		// A single writer is flushed after every value so that each value is sent.
		var buf bytes.Buffer
		w := msgp.NewWriter(&buf)
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			buf.Reset()
			if err := meta.EncodeMsg(w); err != nil {
				b.Fatal(err)
			}
			if err := w.Flush(); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(size, "bytes/msg")
	})

	b.Run("ReadFrom", func(b *testing.B) {
		stream := benchStream(b, func(w io.Writer) error {
			return msgp.Encode(w, meta)
		})

		var (
			r  = bytes.NewReader(nil)
			mr = msgp.NewReader(r)
		)

		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		benchReadStream(b, func() { r.Reset(stream); mr.Reset(r) }, func() error {
			return (&plainMetadata{}).DecodeMsg(mr)
		})
		b.ReportMetric(size, "bytes/msg")
	})
}
