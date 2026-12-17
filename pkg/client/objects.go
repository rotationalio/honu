package client

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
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

// ListOptions configure which objects ListObjects lists and where the list begins. Nil
// or zero valued options list every live object from the start of the collection.
type ListOptions struct {
	// Start is the object ID to begin the list at, if it is not zero: the list has the
	// objects whose ID is greater than or equal to Start.
	Start ulid.ULID

	// IncludeTombstones lists deleted objects as their tombstones, except for
	// destroyed objects (see IncludeDestroyed).
	IncludeTombstones bool

	// IncludeDestroyed lists destroyed objects as their destroy markers, and deleted
	// objects as their tombstones.
	IncludeDestroyed bool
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
// the ID of a live object returns a 409 *errors.StatusError; creating one with the ID of a
// deleted or destroyed object recreates it.
func (s *APIv1) CreateObject(ctx context.Context, collectionID string, obj *Object) (out *metadata.Metadata, err error) {
	var path string
	if path, err = s.objectsPath(collectionID); err != nil {
		return nil, err
	}

	var req *http.Request
	if req, err = s.newObjectRequest(ctx, http.MethodPost, path, obj); err != nil {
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
	var path string
	if path, err = s.objectPath(collectionID, objectID); err != nil {
		return ObjectNotFound, err
	}

	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodHead, path, nil, nil); err != nil {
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
		return ObjectNotFound, &errors.StatusError{Code: rep.StatusCode, Message: http.StatusText(rep.StatusCode)}
	}
}

// RetrieveObject returns the latest version of the object, its metadata and its
// document. The error is a 404 *errors.StatusError if the object has never been stored and
// a 410 if it was deleted or destroyed. The IfNoneMatch option makes it return a nil
// object and ErrNotModified if the ETag matches the latest version.
func (s *APIv1) RetrieveObject(ctx context.Context, collectionID string, objectID ulid.ULID, opts ...RequestOption) (_ *Object, err error) {
	var path string
	if path, err = s.objectPath(collectionID, objectID); err != nil {
		return nil, err
	}

	return s.retrieveObject(ctx, path, opts...)
}

// RetrieveMetadata returns the metadata of the latest version of the object, without
// its document. The errors are the same as for RetrieveObject, including ErrNotModified
// for the IfNoneMatch option.
func (s *APIv1) RetrieveMetadata(ctx context.Context, collectionID string, objectID ulid.ULID, opts ...RequestOption) (out *metadata.Metadata, err error) {
	var path string
	if path, err = s.objectPath(collectionID, objectID); err != nil {
		return nil, err
	}

	out = &metadata.Metadata{}
	if err = s.Retrieve(ctx, path+"/meta", out, opts...); err != nil {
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
// expected version, and the error is a 412 *errors.StatusError otherwise. The error is a
// 404 if the object has never been stored and a 410 if it was deleted or destroyed.
func (s *APIv1) UpdateObject(ctx context.Context, collectionID string, obj *Object, expected *lamport.Scalar) (out *metadata.Metadata, err error) {
	if obj.Metadata == nil || obj.Metadata.ObjectID.IsZero() {
		return nil, ErrMissingObjectID
	}

	var path string
	if path, err = s.objectPath(collectionID, obj.Metadata.ObjectID); err != nil {
		return nil, err
	}

	var req *http.Request
	if req, err = s.newObjectRequest(ctx, http.MethodPut, path, obj); err != nil {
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
// earlier versions are kept. The error is a 404 *errors.StatusError if the object has
// never been stored or is already deleted.
func (s *APIv1) DeleteObject(ctx context.Context, collectionID string, objectID ulid.ULID) error {
	return s.deleteObject(ctx, collectionID, objectID, false)
}

// DestroyObject removes every version of the object and leaves a destroy marker, which
// replicates so that other replicas destroy the object too. The error is a 404
// *errors.StatusError if the object has never been stored or is already destroyed.
func (s *APIv1) DestroyObject(ctx context.Context, collectionID string, objectID ulid.ULID) error {
	return s.deleteObject(ctx, collectionID, objectID, true)
}

// ListObjects returns an iterator over the latest version of each object in the
// collection, in object ID order, read from the replica's stream as it arrives. By
// default only live objects are listed; the options can include deleted objects
// (IncludeTombstones), destroyed objects (IncludeDestroyed, which also includes deleted
// objects), and begin the list at an object ID (Start). Nil options list every live
// object.
//
// The request is sent when the iteration begins, and the stream is closed when it ends
// or the caller stops early. The iteration ends with an error, yielded with a nil
// object, if the request fails (such as a 404 *errors.StatusError for a missing
// collection), if the replica ends the stream early, or if the stream is cut off
// before its status frame (ErrTruncatedStream), so that a partial list is never
// mistaken for a complete one.
func (s *APIv1) ListObjects(ctx context.Context, collectionID string, opts *ListOptions) iter.Seq2[*Object, error] {
	params := url.Values{}
	if opts != nil {
		if !opts.Start.IsZero() {
			params.Set("start", opts.Start.String())
		}
		if opts.IncludeTombstones {
			params.Set("tombstones", "true")
		}
		if opts.IncludeDestroyed {
			params.Set("destroyed", "true")
		}
	}

	var (
		path string
		err  error
	)
	if path, err = s.objectsPath(collectionID); err != nil {
		return errSeq(err)
	}

	return s.streamObjects(ctx, path, &params)
}

// ListVersions returns an iterator over every stored version of the object, from the
// newest to the oldest, including tombstones and destroy markers; a destroyed object
// has only its destroy marker. The iteration is the same as for ListObjects, and ends
// with a 404 *errors.StatusError if the object has never been stored.
func (s *APIv1) ListVersions(ctx context.Context, collectionID string, objectID ulid.ULID) iter.Seq2[*Object, error] {
	var (
		path string
		err  error
	)
	if path, err = s.versionsPath(collectionID, objectID); err != nil {
		return errSeq(err)
	}

	return s.streamObjects(ctx, path, nil)
}

// RetrieveVersion returns the version of the object, its metadata and its document,
// even if the version is a tombstone. The error is a 404 *errors.StatusError if the
// object has never been stored or if the version is not in its history. The IfNoneMatch
// option makes it return a nil object and ErrNotModified if the ETag matches the version.
func (s *APIv1) RetrieveVersion(ctx context.Context, collectionID string, objectID ulid.ULID, version lamport.Scalar, opts ...RequestOption) (_ *Object, err error) {
	var path string
	if path, err = s.versionsPath(collectionID, objectID); err != nil {
		return nil, err
	}

	return s.retrieveObject(ctx, path+"/"+version.String(), opts...)
}

// RestoreVersion writes a new latest version of the object with the document and
// metadata of an earlier version, and returns the metadata of the new version.
// Restoring a version of a deleted object brings it back, and restoring the latest
// version writes nothing and returns it. The error is a 404 *errors.StatusError if the
// object has never been stored or if the version is not in its history, and a 400 if
// the version is a tombstone.
func (s *APIv1) RestoreVersion(ctx context.Context, collectionID string, objectID ulid.ULID, version lamport.Scalar) (out *metadata.Metadata, err error) {
	var path string
	if path, err = s.versionsPath(collectionID, objectID); err != nil {
		return nil, err
	}

	in := &api.RestoreRequest{Version: version.String()}
	out = &metadata.Metadata{}
	if err = s.Create(ctx, path, in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// CountObjects returns the number of live objects in the collection.
func (s *APIv1) CountObjects(ctx context.Context, collectionID string) (_ uint64, err error) {
	var path string
	if path, err = s.collectionPath(collectionID); err != nil {
		return 0, err
	}

	out := &api.CountReply{}
	if err = s.Retrieve(ctx, path+"/count", out); err != nil {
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
// A 304 Not Modified reply has no frame, so it is returned as ErrNotModified.
func (s *APIv1) retrieveObject(ctx context.Context, path string, opts ...RequestOption) (_ *Object, err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, path, nil, nil); err != nil {
		return nil, err
	}
	req.Header.Set("Accept", mime.HONU.String())
	for _, opt := range opts {
		if err = opt(req); err != nil {
			return nil, err
		}
	}

	var rep *http.Response
	if rep, err = s.client.Do(req); err != nil {
		return nil, fmt.Errorf("could not execute request: %w", err)
	}
	defer rep.Body.Close()

	if rep.StatusCode == http.StatusNotModified {
		return nil, ErrNotModified
	}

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

// Returns an iterator over the objects streamed from the path (see ListObjects).
func (s *APIv1) streamObjects(ctx context.Context, path string, params *url.Values) iter.Seq2[*Object, error] {
	return func(yield func(*Object, error) bool) {
		req, err := s.NewRequest(ctx, http.MethodGet, path, nil, params)
		if err != nil {
			yield(nil, err)
			return
		}

		var stream *Stream
		if stream, err = s.Stream(req); err != nil {
			yield(nil, err)
			return
		}

		// The stream is closed when its iterator ends, including when this loop stops.
		for stored, err := range stream.Objects() {
			if err != nil {
				yield(nil, err)
				return
			}

			obj, err := newObject(stored)
			if err != nil {
				yield(nil, err)
				return
			}

			if !yield(obj, nil) {
				return
			}
		}
	}
}

// Deletes or destroys the object.
func (s *APIv1) deleteObject(ctx context.Context, collectionID string, objectID ulid.ULID, destroy bool) (err error) {
	var path string
	if path, err = s.objectPath(collectionID, objectID); err != nil {
		return err
	}

	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodDelete, path, nil, nil); err != nil {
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
func (s *APIv1) objectsPath(collectionID string) (path string, err error) {
	if path, err = s.collectionPath(collectionID); err != nil {
		return "", err
	}
	return path + "/obj", nil
}

// Returns the path of the object in the collection with the ID or name.
func (s *APIv1) objectPath(collectionID string, objectID ulid.ULID) (path string, err error) {
	if path, err = s.objectsPath(collectionID); err != nil {
		return "", err
	}
	return path + "/" + objectID.String(), nil
}

// Returns the path of the versions of the object in the collection with the ID or name.
func (s *APIv1) versionsPath(collectionID string, objectID ulid.ULID) (path string, err error) {
	if path, err = s.objectPath(collectionID, objectID); err != nil {
		return "", err
	}
	return path + "/ver", nil
}

// Returns an iterator that yields only the error, for a list that cannot be requested.
func errSeq(err error) iter.Seq2[*Object, error] {
	return func(yield func(*Object, error) bool) {
		yield(nil, err)
	}
}
