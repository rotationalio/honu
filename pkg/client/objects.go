package client

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// Header keys of object requests that are standard HTTP headers.
const (
	headerContentType = "Content-Type"
	headerIfMatch     = "If-Match"
)

// Object is a version of an object: its metadata and its document. The MIME type of
// the document is the MIME field of the metadata, which is sent as the Content-Type of
// the document when the object is written.
//
// When an object is written, the server sets its version, collection, and timestamps;
// the client sends only the object ID (on Create), the MIME type, and the schema,
// owner, and group of the metadata.
type Object struct {
	Metadata *metadata.Metadata
	Data     []byte
}

// ObjectState is the state of an object reported by ObjectExists.
type ObjectState uint8

const (
	ObjectNotFound ObjectState = iota // the object has never been stored
	ObjectLive                        // the latest version of the object is live
	ObjectDeleted                     // the object was deleted or destroyed
)

// String returns the name of the object state.
func (s ObjectState) String() string {
	switch s {
	case ObjectNotFound:
		return "not found"
	case ObjectLive:
		return "live"
	case ObjectDeleted:
		return "deleted"
	default:
		return fmt.Sprintf("ObjectState(%d)", uint8(s))
	}
}

//===========================================================================
// Object Methods
//===========================================================================

// CreateObject stores a new object in the collection with the ID or name and returns
// its metadata as the replica stored it, with its object ID and first version. The
// replica assigns the object ID unless the metadata has one. Creating an object with
// the ID of a live object returns a 409 *api.StatusError; creating one with the ID of a
// deleted or destroyed object recreates it.
func (s *APIv1) CreateObject(ctx context.Context, collectionID string, obj *Object) (out *metadata.Metadata, err error) {
	var req *http.Request
	if req, err = s.newObjectRequest(ctx, http.MethodPost, objectsPath(collectionID), obj); err != nil {
		return nil, err
	}

	if obj.Metadata != nil && !obj.Metadata.ObjectID.IsZero() {
		req.Header.Set(api.HeaderObjectID, obj.Metadata.ObjectID.String())
	}

	out = &metadata.Metadata{}
	if _, err = s.Do(req, out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// ObjectExists reports whether the object is live, deleted (or destroyed), or has
// never been stored, without reading its document. Since the replica replies without
// a body, an object in a collection that does not exist is reported as not found.
func (s *APIv1) ObjectExists(ctx context.Context, collectionID string, objectID ulid.ULID) (_ ObjectState, err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodHead, objectPath(collectionID, objectID), nil, nil); err != nil {
		return ObjectNotFound, err
	}

	var rep *http.Response
	if rep, err = s.Do(req, nil, false); err != nil {
		return ObjectNotFound, err
	}

	switch rep.StatusCode {
	case http.StatusOK:
		return ObjectLive, nil
	case http.StatusGone:
		return ObjectDeleted, nil
	case http.StatusNotFound:
		return ObjectNotFound, nil
	default:
		return ObjectNotFound, &api.StatusError{Code: rep.StatusCode, Reply: api.Reply{Success: false, Error: http.StatusText(rep.StatusCode)}}
	}
}

// RetrieveObject returns the latest version of the object, its metadata and its
// document. The error is a 404 *api.StatusError if the object has never been stored and
// a 410 if it was deleted or destroyed.
func (s *APIv1) RetrieveObject(ctx context.Context, collectionID string, objectID ulid.ULID) (_ *Object, err error) {
	return s.retrieveObject(ctx, objectPath(collectionID, objectID))
}

// RetrieveMetadata returns the metadata of the latest version of the object, without
// its document. The errors are the same as for RetrieveObject.
func (s *APIv1) RetrieveMetadata(ctx context.Context, collectionID string, objectID ulid.ULID) (out *metadata.Metadata, err error) {
	out = &metadata.Metadata{}
	if err = s.Retrieve(ctx, objectPath(collectionID, objectID)+"/metadata", out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateObject stores the object, identified by the object ID of its metadata, as the
// new latest version of a live object and returns the metadata of the new version. The
// schema, owner, and group of the metadata replace those of the latest version if they
// are set, and are kept otherwise.
//
// If expected is not nil, the update is made only if the latest version is the
// expected version, and the error is a 412 *api.StatusError otherwise. The error is a
// 404 if the object has never been stored and a 410 if it was deleted or destroyed.
func (s *APIv1) UpdateObject(ctx context.Context, collectionID string, obj *Object, expected *lamport.Scalar) (out *metadata.Metadata, err error) {
	if obj.Metadata == nil || obj.Metadata.ObjectID.IsZero() {
		return nil, ErrMissingObjectID
	}

	var req *http.Request
	if req, err = s.newObjectRequest(ctx, http.MethodPut, objectPath(collectionID, obj.Metadata.ObjectID), obj); err != nil {
		return nil, err
	}

	if expected != nil {
		req.Header.Set(headerIfMatch, expected.ETag())
	}

	out = &metadata.Metadata{}
	if _, err = s.Do(req, out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteObject deletes the object by writing a tombstone as its latest version; its
// earlier versions are kept. The error is a 404 *api.StatusError if the object has
// never been stored or is already deleted.
func (s *APIv1) DeleteObject(ctx context.Context, collectionID string, objectID ulid.ULID) error {
	return s.deleteObject(ctx, collectionID, objectID, false)
}

// DestroyObject removes every version of the object and leaves a destroy marker, which
// replicates so that other replicas destroy the object too. The error is a 404
// *api.StatusError if the object has never been stored or is already destroyed.
func (s *APIv1) DestroyObject(ctx context.Context, collectionID string, objectID ulid.ULID) error {
	return s.deleteObject(ctx, collectionID, objectID, true)
}

// CountObjects returns the number of live objects in the collection.
func (s *APIv1) CountObjects(ctx context.Context, collectionID string) (_ uint64, err error) {
	out := &api.CountReply{}
	if err = s.Retrieve(ctx, collectionPath(collectionID)+"/count", out); err != nil {
		return 0, err
	}
	return out.Count, nil
}

//===========================================================================
// Object Helpers
//===========================================================================

// Creates a request whose body is the document of the object, with its MIME type as
// the Content-Type, and the schema, owner, and group of its metadata as Honu headers.
func (s *APIv1) newObjectRequest(ctx context.Context, method, path string, obj *Object) (req *http.Request, err error) {
	if req, err = s.NewRequest(ctx, method, path, nil, nil); err != nil {
		return nil, err
	}

	// The body is set on the request, as http.NewRequest would, so that it can be sent
	// again if the request is retried.
	data := obj.Data
	req.ContentLength = int64(len(data))
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}

	if meta := obj.Metadata; meta != nil {
		if meta.MIME != "" {
			req.Header.Set(headerContentType, meta.MIME)
		}

		if meta.Schema != nil {
			req.Header.Set(api.HeaderSchema, meta.Schema.String())
		}

		if !meta.Owner.IsZero() {
			req.Header.Set(api.HeaderOwner, meta.Owner.String())
		}

		if !meta.Group.IsZero() {
			req.Header.Set(api.HeaderGroup, meta.Group.String())
		}
	}
	return req, nil
}

// Retrieves the object version at the path. The request accepts lani, so that the
// replica sends the stored object, its metadata and its document, as one lani frame.
func (s *APIv1) retrieveObject(ctx context.Context, path string) (_ *Object, err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, path, nil, nil); err != nil {
		return nil, err
	}
	req.Header.Set("Accept", mime.HONU.String())

	var rep *http.Response
	if rep, err = s.client.Do(req); err != nil {
		return nil, fmt.Errorf("could not execute request: %w", err)
	}
	defer rep.Body.Close()

	if rep.StatusCode < 200 || rep.StatusCode >= 300 {
		return nil, decodeError(rep)
	}

	if format, perr := mime.Parse(rep.Header.Get(headerContentType)); perr != nil || format != mime.HONU {
		return nil, fmt.Errorf("%w: %q", ErrUnexpectedContentType, rep.Header.Get(headerContentType))
	}

	// lani.ReadFrame reads the frame size one byte at a time, so buffer the body.
	var payload []byte
	if payload, _, err = lani.ReadFrame(bufio.NewReader(rep.Body)); err != nil {
		return nil, fmt.Errorf("could not read the object: %w", err)
	}
	return newObject(object.Object(payload))
}

// Deletes or destroys the object.
func (s *APIv1) deleteObject(ctx context.Context, collectionID string, objectID ulid.ULID, destroy bool) (err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodDelete, objectPath(collectionID, objectID), nil, nil); err != nil {
		return err
	}

	if destroy {
		req.Header.Set(api.HeaderDestroy, "true")
	}

	if _, err = s.Do(req, nil, true); err != nil {
		return err
	}
	return nil
}

// Returns the object of a stored object, which the caller owns: its document refers to
// the stored object rather than being copied.
func newObject(stored object.Object) (obj *Object, err error) {
	obj = &Object{}
	if obj.Metadata, err = stored.Metadata(); err != nil {
		return nil, fmt.Errorf("could not decode the metadata of the object: %w", err)
	}

	if obj.Data, err = stored.Data(); err != nil {
		return nil, fmt.Errorf("could not read the document of the object: %w", err)
	}
	return obj, nil
}

// Returns the path of the objects of the collection with the ID or name.
func objectsPath(collectionID string) string {
	return collectionPath(collectionID) + "/objects"
}

// Returns the path of the object in the collection with the ID or name.
func objectPath(collectionID string, objectID ulid.ULID) string {
	return objectsPath(collectionID) + "/" + objectID.String()
}
