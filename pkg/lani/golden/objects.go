package golden

import (
	"bytes"
	"encoding/json"
	"io"

	api "go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/x/region"
)

// The directory of the vectors of whole response bodies: stored objects, object
// streams, and collection lists. Each file is a complete response body.
const bodies = "bodies"

// Response body vector types.
const (
	TypeObject         = "Object"
	TypeObjectStream   = "ObjectStream"
	TypeCollectionList = "CollectionList"
)

// Object is a stored object: a version of a document and its metadata. Its encoding
// is the body that the object routes send for application/honu+lani, a frame that
// holds the stored object. Its JSON is the form that object streams use, with the
// document in base64.
type Object struct {
	Metadata *metadata.Metadata `json:"metadata"`
	Data     []byte             `json:"data"`
}

// ObjectStream is a stream of stored objects, which always ends with a status. Its
// encoding is the body of a stream for application/honu+lani: a kind byte before each
// frame. Its JSON is a list of the lines of the stream for application/json: an
// {"object": ...} line for each object and a {"status": ...} line at the end.
type ObjectStream struct {
	Objects []*Object
	Status  *api.StreamStatus
}

// A line of an object stream in JSON.
type streamLine struct {
	Object *Object           `json:"object,omitempty"`
	Status *api.StreamStatus `json:"status,omitempty"`
}

func init() {
	codecs[TypeObject] = codec{
		dir: bodies,
		encode: func(v any) ([]byte, error) {
			obj, ok := v.(*Object)
			if !ok {
				return nil, errors.Fmt("%w: %T is not *Object", ErrTypeMismatch, v)
			}

			var buf bytes.Buffer
			if err := writeObject(&buf, obj); err != nil {
				return nil, err
			}
			return buf.Bytes(), nil
		},
		decode: func(data []byte) (_ any, err error) {
			r := bytes.NewReader(data)

			var obj *Object
			if obj, err = readObject(r); err != nil {
				return nil, err
			}

			if r.Len() > 0 {
				return nil, lani.ErrTrailingData
			}
			return obj, nil
		},
		json: func(v any) (json.RawMessage, error) {
			if _, ok := v.(*Object); !ok {
				return nil, errors.Fmt("%w: %T is not *Object", ErrTypeMismatch, v)
			}
			return json.Marshal(v)
		},
	}

	codecs[TypeObjectStream] = codec{
		dir:    bodies,
		encode: encodeStream,
		decode: decodeStream,
		json: func(v any) (json.RawMessage, error) {
			stream, ok := v.(*ObjectStream)
			if !ok {
				return nil, errors.Fmt("%w: %T is not *ObjectStream", ErrTypeMismatch, v)
			}

			lines := make([]streamLine, 0, len(stream.Objects)+1)
			for _, obj := range stream.Objects {
				lines = append(lines, streamLine{Object: obj})
			}
			lines = append(lines, streamLine{Status: stream.Status})
			return json.Marshal(lines)
		},
	}

	codecs[TypeCollectionList] = codec{
		dir: bodies,
		encode: func(v any) ([]byte, error) {
			list, ok := v.([]*metadata.Collection)
			if !ok {
				return nil, errors.Fmt("%w: %T is not []*Collection", ErrTypeMismatch, v)
			}

			var buf bytes.Buffer
			for _, collection := range list {
				if _, err := lani.WriteTo(&buf, collection); err != nil {
					return nil, err
				}
			}
			return buf.Bytes(), nil
		},
		decode: func(data []byte) (any, error) {
			// The list is the frames until the end of the body.
			r := bytes.NewReader(data)
			list := make([]*metadata.Collection, 0)
			for {
				collection := &metadata.Collection{}
				if _, err := lani.ReadFrom(r, collection); err != nil {
					if err == io.EOF {
						return list, nil
					}
					return nil, err
				}
				list = append(list, collection)
			}
		},
		json: func(v any) (json.RawMessage, error) {
			if _, ok := v.([]*metadata.Collection); !ok {
				return nil, errors.Fmt("%w: %T is not []*Collection", ErrTypeMismatch, v)
			}
			return json.Marshal(v)
		},
	}
}

// Writes the object as the object routes do: a frame that holds the stored object.
func writeObject(w io.Writer, obj *Object) error {
	stored, err := object.Marshal(obj.Metadata, obj.Data)
	if err != nil {
		return err
	}

	_, err = lani.WriteFrame(w, stored)
	return err
}

// Reads a frame that holds a stored object.
func readObject(r io.Reader) (_ *Object, err error) {
	var payload []byte
	if payload, _, err = lani.ReadFrame(r); err != nil {
		return nil, err
	}

	stored := object.Object(payload)
	obj := &Object{}
	if obj.Metadata, err = stored.Metadata(); err != nil {
		return nil, err
	}

	if obj.Data, err = stored.Data(); err != nil {
		return nil, err
	}
	return obj, nil
}

func encodeStream(v any) ([]byte, error) {
	stream, ok := v.(*ObjectStream)
	if !ok {
		return nil, errors.Fmt("%w: %T is not *ObjectStream", ErrTypeMismatch, v)
	}

	if stream.Status == nil {
		return nil, ErrNoStreamStatus
	}

	var buf bytes.Buffer
	for _, obj := range stream.Objects {
		buf.WriteByte(api.FrameObject)
		if err := writeObject(&buf, obj); err != nil {
			return nil, err
		}
	}

	buf.WriteByte(api.FrameStatus)
	if _, err := lani.WriteTo(&buf, stream.Status); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Reads frames until the status frame, which must be the last bytes of the stream.
func decodeStream(data []byte) (_ any, err error) {
	r := bytes.NewReader(data)
	stream := &ObjectStream{}

	for {
		var kind byte
		if kind, err = r.ReadByte(); err != nil {
			// A stream that ends without a status was cut short.
			return nil, ErrNoStreamStatus
		}

		switch kind {
		case api.FrameObject:
			var obj *Object
			if obj, err = readObject(r); err != nil {
				return nil, err
			}
			stream.Objects = append(stream.Objects, obj)

		case api.FrameStatus:
			stream.Status = &api.StreamStatus{}
			if _, err = lani.ReadFrom(r, stream.Status); err != nil {
				return nil, err
			}

			if r.Len() > 0 {
				return nil, ErrDataAfterStatus
			}
			return stream, nil

		default:
			return nil, errors.Fmt("%w: 0x%02x", ErrUnknownFrameKind, kind)
		}
	}
}

// Returns the vectors of stored objects, object streams, and collection lists.
func bodyVectors() []Vector {
	return []Vector{
		// Stored objects
		{Name: "Object-document", Type: TypeObject, Value: documentObject(), Description: "a stored object in a frame: the storage version 01, the length-prefixed document, and the metadata as a nested struct"},
		Vector{Name: "Object-empty-document", Type: TypeObject, Value: emptyObject(), Description: "an empty document is a length of zero and decodes as null: it is not a tombstone"}.DecodesAs(&Object{Metadata: emptyObject().Metadata}),
		{Name: "Object-tombstone", Type: TypeObject, Value: tombstoneObject(), Description: "a tombstone has no document and its version is marked as a tombstone"},
		{Name: "Object-destroyed", Type: TypeObject, Value: destroyedObject(), Description: "a destroy marker is a tombstone whose version is also marked as destroyed"},

		// Object streams
		{Name: "ObjectStream-complete", Type: TypeObjectStream, Value: completeStream(), Description: "a stream that sent every object: an object frame for each object, then a status frame with code 200"},
		{Name: "ObjectStream-error", Type: TypeObjectStream, Value: errorStream(), Description: "a stream that was cut short by an error: its status frame has the code of the error"},
		{Name: "ObjectStream-empty", Type: TypeObjectStream, Value: &ObjectStream{Status: &api.StreamStatus{Code: 200}}, Description: "a stream with no objects is only a status frame"},

		// Collection lists
		{Name: "CollectionList-two", Type: TypeCollectionList, Value: []*metadata.Collection{fullCollection(), requiredCollection()}, Description: "a list of collections is a frame for each collection, read until the end of the body"},
		{Name: "CollectionList-empty", Type: TypeCollectionList, Value: []*metadata.Collection{}, Description: "an empty list is an empty body"},
	}
}

// Returns the metadata of a live object at the version, with only its required
// fields and its publisher set.
func objectMetadata(version *metadata.Version) *metadata.Metadata {
	meta := requiredMetadata()
	meta.Version = version
	meta.Publisher = requiredPublisher()
	meta.Modified = version.Created
	return meta
}

func documentObject() *Object {
	return &Object{
		Metadata: objectMetadata(&metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 2}, Region: region.LKE_US_EAST_1A, Parent: &lamport.Scalar{PID: 8, VID: 1}, Created: modified}),
		Data:     []byte(`{"name":"Honu"}`),
	}
}

func emptyObject() *Object {
	return &Object{
		Metadata: objectMetadata(&metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 3}, Region: region.LKE_US_EAST_1A, Parent: &lamport.Scalar{PID: 8, VID: 2}, Created: modified}),
		Data:     []byte{},
	}
}

func tombstoneObject() *Object {
	return &Object{
		Metadata: objectMetadata(&metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 4}, Region: region.LKE_US_EAST_1A, Parent: &lamport.Scalar{PID: 8, VID: 3}, Tombstone: true, Created: modified}),
	}
}

func destroyedObject() *Object {
	return &Object{
		Metadata: objectMetadata(&metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 5}, Region: region.LKE_US_EAST_1A, Parent: &lamport.Scalar{PID: 8, VID: 4}, Tombstone: true, Destroyed: true, Created: modified}),
	}
}

func completeStream() *ObjectStream {
	first := &Object{Metadata: objectMetadata(requiredVersion()), Data: []byte(`{"name":"Lani"}`)}
	return &ObjectStream{
		Objects: []*Object{first, documentObject()},
		Status:  &api.StreamStatus{Code: 200, Count: 2},
	}
}

func errorStream() *ObjectStream {
	return &ObjectStream{
		Objects: []*Object{documentObject()},
		Status:  &api.StreamStatus{Code: 500, Message: "internal server error", Count: 1},
	}
}
