package client

import (
	"fmt"

	"github.com/tinylib/msgp/msgp"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
)

// The msgpack helpers store Go values as msgpack documents, encoded and decoded with
// the code that github.com/tinylib/msgp generates for their types (add
// "//go:generate msgp" to the file that declares them).
//
//	obj, err := client.EncodeMsgpack(&Duck{Name: "mallard"})
//	obj.Metadata.Schema = schema
//	meta, err := cli.CreateObject(ctx, "ducks", obj)
//
//	obj, err = cli.RetrieveObject(ctx, "ducks", meta.ObjectID)
//	duck, err := client.DecodeMsgpack[Duck](obj)

// EncodeMsgpack returns an object whose document is the value encoded as msgpack, and
// whose metadata has the msgpack MIME type. Set the object ID, schema, owner, or group
// on its metadata before it is created if they are needed.
func EncodeMsgpack(v msgp.Marshaler) (_ *Object, err error) {
	obj := &Object{Metadata: &metadata.Metadata{MIME: mime.MSGPACK.ContentType()}}
	if obj.Data, err = v.MarshalMsg(nil); err != nil {
		return nil, fmt.Errorf("could not encode the document as msgpack: %w", err)
	}
	return obj, nil
}

// DecodeMsgpack decodes the msgpack document of the object into a new value of type T.
// It returns ErrNotMsgpack if the MIME type of the object is not msgpack, and
// ErrTrailingData if the document has data after the value.
func DecodeMsgpack[T any, P interface {
	*T
	msgp.Unmarshaler
}](obj *Object) (_ P, err error) {
	if obj.Metadata == nil {
		return nil, ErrNotMsgpack
	}

	if format, perr := mime.Parse(obj.Metadata.MIME); perr != nil || format != mime.MSGPACK {
		return nil, fmt.Errorf("%w: %q", ErrNotMsgpack, obj.Metadata.MIME)
	}

	v := P(new(T))
	var rest []byte
	if rest, err = v.UnmarshalMsg(obj.Data); err != nil {
		return nil, fmt.Errorf("could not decode the msgpack document: %w", err)
	}

	if len(rest) > 0 {
		return nil, ErrTrailingData
	}
	return v, nil
}
