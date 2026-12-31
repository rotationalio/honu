/*
Package golden generates the msgpack golden test vectors: a zip archive of values
encoded by the code that msgp generates for them, and a manifest that describes them,
so that clients in other languages can check that they encode and decode msgpack
exactly as Honu does. The archive has the layout of the lani golden vectors (see
go.rtnl.ai/honu/pkg/lani/golden). It is published on the documentation site at
https://honudb.dev/msgpack/golden.zip and is regenerated with:

	go run ./cmd/golden -format msgpack
*/
package golden

import (
	"encoding/json"
	"io"
	"path"
	"reflect"

	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/errors"
	lani "go.rtnl.ai/honu/pkg/lani/golden"
)

// The directory of the vector files in the archive.
const types = "types"

// Vector is a value that is encoded into the archive with its generated msgp code.
type Vector struct {
	Name        string
	Description string
	Value       msgp.Marshaler
}

// Type returns the name of the Go type of the value, which is the type of the vector.
func (v Vector) Type() string {
	return reflect.TypeOf(v.Value).Elem().Name()
}

// File returns the path of the vector's encoding in the archive.
func (v Vector) File() string {
	return path.Join(types, v.Name+".bin")
}

// Generate writes the golden vector archive to w.
func Generate(w io.Writer) (err error) {
	var vectors []Vector
	if vectors, err = Vectors(); err != nil {
		return err
	}

	manifest := lani.Manifest{Format: lani.FormatVersion, Vectors: make([]lani.Entry, 0, len(vectors))}
	files := make([][]byte, 0, len(vectors))

	for _, v := range vectors {
		entry := lani.Entry{Name: v.Name, Type: v.Type(), File: v.File(), Description: v.Description}
		if entry.Value, err = json.Marshal(v.Value); err != nil {
			return errors.Fmt("vector %q: %w", v.Name, err)
		}

		var data []byte
		if data, err = v.Value.MarshalMsg(nil); err != nil {
			return errors.Fmt("vector %q: %w", v.Name, err)
		}

		manifest.Vectors = append(manifest.Vectors, entry)
		files = append(files, data)
	}

	return lani.WriteArchive(w, manifest, files)
}

// Vectors returns every golden vector in the order that they are written to the
// archive: the values that are shared with the lani golden vectors, and then the zero
// values and the other cases that are particular to msgpack.
func Vectors() (_ []Vector, err error) {
	var vectors []Vector
	if vectors, err = sharedVectors(); err != nil {
		return nil, err
	}

	vectors = append(vectors, zeroVectors()...)
	return append(vectors, edgeVectors()...), nil
}
