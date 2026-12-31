/*
Package golden generates the lani golden test vectors: a zip archive of encoded values
and a manifest that describes them, so that clients in other languages can check that
they encode and decode lani exactly as Honu does. The archive is published on the
documentation site at https://honudb.dev/lani/golden.zip and is regenerated with:

	go run ./cmd/golden -format lani

The contents of the archive are deterministic: the same vectors always produce the same
files, in the same order, with the same bytes. Only the zip headers, such as the time
that each file was modified, change from one run to the next (see SameContents).
*/
package golden

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"path"
	"time"

	"go.rtnl.ai/honu/pkg/errors"
)

// FormatVersion is the version of the layout of the archive and of the manifest, and
// of the conventions used to describe values in JSON. It changes only when a client
// that reads the vectors has to change to read them; adding vectors does not change it.
const FormatVersion = 1

// ManifestFile is the name of the manifest in the archive.
const ManifestFile = "manifest.json"

// Manifest describes every vector in the archive, in the order that the vector files
// are stored in the zip.
type Manifest struct {
	Format  int     `json:"format"`
	Vectors []Entry `json:"vectors"`
}

// Entry describes one vector in the manifest: its type, the file in the archive that
// holds its encoding, and its value in JSON. Decoded is only present when decoding the
// file does not give back Value, e.g. when an empty byte slice is decoded as null; the
// file is the encoding of both values.
type Entry struct {
	Name        string          `json:"name"`
	Type        string          `json:"type"`
	File        string          `json:"file"`
	Description string          `json:"description"`
	Value       json.RawMessage `json:"value"`
	Decoded     json.RawMessage `json:"decoded,omitempty"`
}

// Vector is a value that is encoded into the archive. Type names the codec that
// encodes the value, which must be of the Go type that the codec expects.
type Vector struct {
	Name        string
	Type        string
	Description string
	Value       any

	// Set by DecodesAs when decoding the encoding of Value gives a different value.
	decoded   any
	hasDecode bool
}

// DecodesAs returns a copy of the vector that records the value that decoding gives
// when it differs from the value that is encoded.
func (v Vector) DecodesAs(decoded any) Vector {
	v.decoded, v.hasDecode = decoded, true
	return v
}

// Decoded returns the value that decoding the vector's encoding gives.
func (v Vector) Decoded() any {
	if v.hasDecode {
		return v.decoded
	}
	return v.Value
}

// File returns the path of the vector's encoding in the archive.
func (v Vector) File() (string, error) {
	c, ok := codecs[v.Type]
	if !ok {
		return "", errors.Fmt("%w: %q", ErrUnknownType, v.Type)
	}
	return path.Join(c.dir, v.Name+".bin"), nil
}

// Encode returns the bytes of the vector's file in the archive.
func (v Vector) Encode() ([]byte, error) {
	c, ok := codecs[v.Type]
	if !ok {
		return nil, errors.Fmt("%w: %q", ErrUnknownType, v.Type)
	}
	return c.encode(v.Value)
}

// JSON returns the value of the vector as it is described in the manifest.
func (v Vector) JSON() (json.RawMessage, error) {
	c, ok := codecs[v.Type]
	if !ok {
		return nil, errors.Fmt("%w: %q", ErrUnknownType, v.Type)
	}
	return c.json(v.Value)
}

// Vectors returns every golden vector in the order that they are written to the archive.
func Vectors() []Vector {
	vectors := append(primitiveVectors(), typeVectors()...)
	return append(vectors, bodyVectors()...)
}

// Generate writes the golden vector archive to w.
func Generate(w io.Writer) error {
	return Write(w, Vectors())
}

// Write writes an archive of the vectors to w: the manifest first and then the
// encoding of each vector, in the order of the vectors.
func Write(w io.Writer, vectors []Vector) (err error) {
	manifest := Manifest{Format: FormatVersion, Vectors: make([]Entry, 0, len(vectors))}
	files := make([][]byte, 0, len(vectors))
	seen := make(map[string]struct{}, len(vectors))

	for _, v := range vectors {
		if v.Name == "" {
			return ErrNoVectorName
		}

		if _, ok := seen[v.Name]; ok {
			return errors.Fmt("%w: %q", ErrDuplicateVector, v.Name)
		}
		seen[v.Name] = struct{}{}

		var entry Entry
		if entry, err = describe(v); err != nil {
			return errors.Fmt("vector %q: %w", v.Name, err)
		}

		var data []byte
		if data, err = codecs[v.Type].encode(v.Value); err != nil {
			return errors.Fmt("vector %q: %w", v.Name, err)
		}

		manifest.Vectors = append(manifest.Vectors, entry)
		files = append(files, data)
	}

	return WriteArchive(w, manifest, files)
}

// WriteArchive writes an archive to w: the manifest first and then the contents of the
// file of each of its vectors, where files are in the order of the vectors. It is also
// how the golden vectors of other encodings are written.
func WriteArchive(w io.Writer, manifest Manifest, files [][]byte) (err error) {
	if len(files) != len(manifest.Vectors) {
		return errors.Fmt("%w: %d files for %d vectors", ErrFileCount, len(files), len(manifest.Vectors))
	}

	var data []byte
	if data, err = json.MarshalIndent(manifest, "", "  "); err != nil {
		return err
	}

	// Every file in the archive is given the same modification time.
	modified := time.Now().UTC().Truncate(time.Second)

	archive := zip.NewWriter(w)
	if err = store(archive, ManifestFile, append(data, '\n'), modified); err != nil {
		return err
	}

	for i, entry := range manifest.Vectors {
		if err = store(archive, entry.File, files[i], modified); err != nil {
			return err
		}
	}
	return archive.Close()
}

// Returns the manifest entry of the vector.
func describe(v Vector) (entry Entry, err error) {
	entry = Entry{Name: v.Name, Type: v.Type, Description: v.Description}
	if entry.File, err = v.File(); err != nil {
		return entry, err
	}

	c := codecs[v.Type]
	if entry.Value, err = c.json(v.Value); err != nil {
		return entry, err
	}

	if v.hasDecode {
		if entry.Decoded, err = c.json(v.decoded); err != nil {
			return entry, err
		}
	}
	return entry, nil
}

// Adds a file to the archive. The files are stored without compression so that the
// archive does not change if the compressor in the Go standard library changes.
func store(archive *zip.Writer, name string, data []byte, modified time.Time) error {
	header := &zip.FileHeader{Name: name, Method: zip.Store, Modified: modified}
	header.SetMode(0o644)

	w, err := archive.CreateHeader(header)
	if err != nil {
		return err
	}

	_, err = io.Copy(w, bytes.NewReader(data))
	return err
}

// SameContents reports whether two archives hold the same files, in the same order,
// with the same bytes. The zip headers, such as the modification times of the files,
// are not compared, so an archive that is regenerated from the same vectors has the
// same contents as the archive it replaces.
func SameContents(a, b []byte) (_ bool, err error) {
	var fa, fb []*zip.File
	if fa, err = archiveFiles(a); err != nil {
		return false, err
	}

	if fb, err = archiveFiles(b); err != nil {
		return false, err
	}

	if len(fa) != len(fb) {
		return false, nil
	}

	for i := range fa {
		if fa[i].Name != fb[i].Name {
			return false, nil
		}

		var da, db []byte
		if da, err = readFile(fa[i]); err != nil {
			return false, err
		}

		if db, err = readFile(fb[i]); err != nil {
			return false, err
		}

		if !bytes.Equal(da, db) {
			return false, nil
		}
	}
	return true, nil
}

func archiveFiles(data []byte) ([]*zip.File, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	return archive.File, nil
}

// Reads a file from an archive; reading to the end checks the file's checksum.
func readFile(f *zip.File) (_ []byte, err error) {
	var r io.ReadCloser
	if r, err = f.Open(); err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}
