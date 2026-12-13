package golden

import (
	"encoding/json"
	"io"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
)

// A codec encodes and decodes the values of one vector type and describes them in
// JSON. Its encoding is the bytes of a vector's file, and its directory is the
// directory of those files in the archive.
type codec struct {
	dir    string
	encode func(any) ([]byte, error)
	decode func([]byte) (any, error)
	json   func(any) (json.RawMessage, error)
}

// The codec of every vector type, by the name of the type in the manifest.
var codecs = map[string]codec{}

// Registers a codec for a value that is encoded on its own, without a frame, by the
// methods of the lani encoder and decoder. toJSON returns the value that is marshaled
// to describe a value in the manifest.
func bare[T any](
	dir, name string,
	enc func(*lani.Encoder, T) (int, error),
	dec func(*lani.Decoder) (T, error),
	toJSON func(T) any,
) {
	codecs[name] = codec{
		dir: dir,
		encode: func(v any) ([]byte, error) {
			t, ok := v.(T)
			if !ok {
				return nil, errors.Fmt("%w: %T is not %s", ErrTypeMismatch, v, name)
			}

			e := lani.NewEncoder(nil)
			if _, err := enc(e, t); err != nil {
				return nil, err
			}
			return e.Bytes(), nil
		},
		decode: func(data []byte) (_ any, err error) {
			d := lani.NewDecoder(data)

			var t T
			if t, err = dec(d); err != nil {
				return nil, err
			}

			// The file must be exactly one encoding.
			if _, err = d.DecodeByte(); err != io.EOF {
				return nil, lani.ErrTrailingData
			}
			return t, nil
		},
		json: func(v any) (json.RawMessage, error) {
			t, ok := v.(T)
			if !ok {
				return nil, errors.Fmt("%w: %T is not %s", ErrTypeMismatch, v, name)
			}
			return json.Marshal(toJSON(t))
		},
	}
}
