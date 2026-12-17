package server

import (
	"fmt"
	"io"
	stdmime "mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// Header keys for object requests and responses that are not in the render package.
const (
	headerETag         = "ETag"
	headerIfMatch      = "If-Match"
	headerLastModified = "Last-Modified"
)

var laniContentType = mime.HONU.ContentType()

//===========================================================================
// Object Handlers
//===========================================================================

// CreateObject stores the request body as the document of a new object. The document's
// Content-Type is stored as the object's MIME type, and the Honu metadata headers set
// its schema, owner, and group. The store assigns the object ID unless the client sends
// one in the Honu-Object-ID header. Creating an object with the ID of a deleted or
// destroyed object recreates it as the next version after its tombstone.
//
// The reply is 201 with the object's metadata, the object headers, and the Location of
// the object; 409 if the object already exists.
func (s *Server) CreateObject(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	meta := &metadata.Metadata{}
	if value := r.Header.Get(api.HeaderObjectID); value != "" {
		if meta.ObjectID, err = object.ParseID(value); err != nil {
			return err
		}
	}

	if err = parseMetadataHeaders(r, meta); err != nil {
		return err
	}

	// The document is read before the write transaction begins, so that a slow client
	// does not hold the database's single write transaction.
	var data []byte
	if data, err = s.readDocument(w, r, meta); err != nil {
		return err
	}

	err = db.Update(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}
		return c.Create(meta, data)
	})
	if err != nil {
		return err
	}

	w.Header().Set("Location", r.URL.JoinPath(meta.ObjectID.String()).Path)
	return writeMetadata(w, r, http.StatusCreated, meta)
}

// RetrieveObject writes the latest version of an object (see writeObject), or the
// version in the path for the …/ver/{ver} route, and also serves HEAD
// requests, which receive the same headers without the body.
//
// For the latest version, the reply is 404 if the object has never been stored, and
// 410 if it was deleted or destroyed; the 410 reply carries the headers of the
// tombstone, so that a client can see when and at which version the object was
// deleted. A requested version is returned even if it is a tombstone, and the reply is
// 404 if the version is not in the history of the object.
//
// If the object exists, the reply is 304 with the headers and no body if If-None-Match
// matches the ETag of the version; the 404 and 410 replies are sent whatever it says.
func (s *Server) RetrieveObject(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var (
		id      ulid.ULID
		version *lamport.Scalar
	)

	if id, version, err = objectVersion(r); err != nil {
		return err
	}

	// The object is copied out of the database by Retrieve, so it is written after the
	// read transaction ends.
	var obj object.Object
	err = db.View(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}

		if obj, err = c.Retrieve(id, version); errors.Is(err, errors.ErrDeleted) {
			setTombstoneHeaders(w.Header(), c, id)
		}
		return err
	})
	if err != nil {
		return err
	}

	// The headers are set before the If-None-Match check so that a 304 reply describes
	// the version that the client already holds.
	var meta *metadata.Metadata
	if meta, err = obj.Metadata(); err != nil {
		return err
	}

	setObjectHeaders(w.Header(), meta)
	if notModified(w, r) {
		return nil
	}
	return writeObject(w, r, http.StatusOK, obj)
}

// ObjectMetadata writes the metadata of the latest version of an object, or of the
// version in the path for the …/ver/{ver}/meta route, without its
// document, in the negotiated content type. The replies, including 304 for If-None-Match,
// are the same as for RetrieveObject.
func (s *Server) ObjectMetadata(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var (
		id      ulid.ULID
		version *lamport.Scalar
	)

	if id, version, err = objectVersion(r); err != nil {
		return err
	}

	var meta *metadata.Metadata
	err = db.View(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}

		if meta, err = c.Metadata(id, version); errors.Is(err, errors.ErrDeleted) {
			setTombstoneHeaders(w.Header(), c, id)
		}
		return err
	})
	if err != nil {
		return err
	}

	setObjectHeaders(w.Header(), meta)
	if notModified(w, r) {
		return nil
	}
	return writeMetadata(w, r, http.StatusOK, meta)
}

// RestoreObject restores an earlier version of an object, in the request body as an
// api.RestoreRequest, by writing a new version that copies its document and metadata.
// Restoring a version of a deleted object brings the object back.
//
// The reply is 201 with the metadata of the new version and its Location, or 200 with
// the metadata of the latest version if the requested version is already the latest
// (nothing is written). It is 404 if the object has never been stored or if the
// version is not in its history, and 400 if the version is a tombstone.
func (s *Server) RestoreObject(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var id ulid.ULID
	if id, err = object.ParseID(r.PathValue("obj")); err != nil {
		return err
	}

	in := &api.RestoreRequest{}
	if err = mime.Bind(w, r, in); err != nil {
		return err
	}

	if err = in.Validate(); err != nil {
		return err
	}

	var version lamport.Scalar
	if version, err = lamport.Parse(in.Version); err != nil {
		return err
	}

	var meta *metadata.Metadata
	err = db.Update(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}

		meta, err = c.Restore(id, version)
		return err
	})
	if err != nil {
		return err
	}

	// Restoring the latest version writes nothing and returns it.
	if meta.Version.Scalar.Equals(&version) {
		return writeMetadata(w, r, http.StatusOK, meta)
	}

	w.Header().Set("Location", r.URL.JoinPath(meta.Version.Scalar.String()).Path)
	return writeMetadata(w, r, http.StatusCreated, meta)
}

// UpdateObject stores the request body as the document of a new version of a live
// object. The document's Content-Type is stored as the MIME type, and the Honu
// metadata headers that are sent replace the schema, owner, and group of the latest
// version; the fields whose headers are not sent are kept.
//
// If-Match with the ETag of the latest version makes the update conditional: the
// reply is 412 if the latest version is not that version. The reply is 200 with the
// new version's metadata and object headers, 404 if the object has never been stored,
// and 410 if it was deleted or destroyed.
func (s *Server) UpdateObject(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var id ulid.ULID
	if id, err = object.ParseID(r.PathValue("obj")); err != nil {
		return err
	}

	var expected *lamport.Scalar
	if expected, err = parseIfMatch(r); err != nil {
		return err
	}

	// The headers are parsed into an empty metadata first, to find out which fields
	// the client set; they are applied to the latest version in the transaction.
	update := &metadata.Metadata{}
	if err = parseMetadataHeaders(r, update); err != nil {
		return err
	}

	var data []byte
	if data, err = s.readDocument(w, r, update); err != nil {
		return err
	}

	var meta *metadata.Metadata
	err = db.Update(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}

		if meta, err = c.Metadata(id, nil); err != nil {
			return err
		}

		meta.MIME = update.MIME
		applyMetadataHeaders(r, meta, update)
		return c.Update(meta, data, expected)
	})
	if err != nil {
		return err
	}

	return writeMetadata(w, r, http.StatusOK, meta)
}

// DeleteObject deletes an object by writing a tombstone, or destroys it if the
// Honu-Destroy header is true, removing its version history and leaving a destroy
// marker. The reply is 204, or 404 if the object is missing or already deleted (for a
// delete) or already destroyed (for a destroy). A Honu-Destroy header that is not true
// or false is rejected with 400.
func (s *Server) DeleteObject(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var id ulid.ULID
	if id, err = object.ParseID(r.PathValue("obj")); err != nil {
		return err
	}

	var destroy bool
	if destroy, err = parseDestroy(r); err != nil {
		return err
	}

	err = db.Update(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}

		if destroy {
			return c.Destroy(id)
		}
		return c.Delete(id)
	})
	if err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

//===========================================================================
// Object Requests
//===========================================================================

// Parses the object ID in the path of the request and, for the routes of a version of
// an object, the version in the path; the version is nil for the routes of the latest
// version, whose patterns have no version wildcard.
func objectVersion(r *http.Request) (id ulid.ULID, version *lamport.Scalar, err error) {
	if id, err = object.ParseID(r.PathValue("obj")); err != nil {
		return ulid.Zero, nil, err
	}

	if value := r.PathValue("ver"); value != "" {
		var parsed lamport.Scalar
		if parsed, err = lamport.Parse(value); err != nil {
			return ulid.Zero, nil, err
		}
		version = &parsed
	}
	return id, version, nil
}

// Opens the collection in the clct path value of the request, which is either
// a collection ID or a name.
func (s *Server) collection(tx *store.Tx, r *http.Request) (*store.Collection, error) {
	return tx.Collection(parseIdentifier(r.PathValue("clct")))
}

// Reads the document in the request body and stores its Content-Type as the MIME type
// of the metadata. The Content-Type is required (415 if it is missing or is not a valid
// media type) and is stored in its canonical form, e.g. "application/json;
// charset=utf-8". The body is limited to the maximum document size (413).
func (s *Server) readDocument(w http.ResponseWriter, r *http.Request, meta *metadata.Metadata) (data []byte, err error) {
	contentType := strings.TrimSpace(r.Header.Get(render.ContentType))
	if contentType == "" {
		return nil, errors.ErrMissingContentType
	}

	mediaType, params, perr := stdmime.ParseMediaType(contentType)
	if perr != nil {
		return nil, errors.ErrInvalidContentType
	}

	// FormatMediaType returns an empty string if the type cannot be formatted.
	if meta.MIME = stdmime.FormatMediaType(mediaType, params); meta.MIME == "" {
		return nil, errors.ErrInvalidContentType
	}

	limit := s.conf.DocumentSizeLimit()
	if r.ContentLength > limit {
		return nil, errors.ErrDocumentTooLarge
	}

	body := http.MaxBytesReader(w, r.Body, limit)
	defer body.Close()

	if data, err = io.ReadAll(body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, errors.ErrDocumentTooLarge
		}
		return nil, fmt.Errorf("could not read the document: %w", err)
	}
	return data, nil
}

// Parses the Honu metadata headers of the request (schema, owner, and group) into the
// metadata. A header that is not sent leaves its field unchanged.
func parseMetadataHeaders(r *http.Request, meta *metadata.Metadata) (err error) {
	if value := r.Header.Get(api.HeaderSchema); value != "" {
		if meta.Schema, err = metadata.ParseSchemaVersion(value); err != nil {
			return err
		}
	}

	if value := r.Header.Get(api.HeaderOwner); value != "" {
		if meta.Owner, err = ulid.Parse(value); err != nil {
			return errors.ErrInvalidOwner
		}
	}

	if value := r.Header.Get(api.HeaderGroup); value != "" {
		if meta.Group, err = ulid.Parse(value); err != nil {
			return errors.ErrInvalidGroup
		}
	}
	return nil
}

// Copies the fields of the update whose Honu metadata headers were sent in the request
// to the metadata, keeping the other fields of the metadata.
func applyMetadataHeaders(r *http.Request, meta, update *metadata.Metadata) {
	if r.Header.Get(api.HeaderSchema) != "" {
		meta.Schema = update.Schema
	}

	if r.Header.Get(api.HeaderOwner) != "" {
		meta.Owner = update.Owner
	}

	if r.Header.Get(api.HeaderGroup) != "" {
		meta.Group = update.Group
	}
}

// Parses the Honu-Destroy header: true destroys the object, and false or no header
// deletes it. The values are not case sensitive; any other value is ErrInvalidDestroy.
func parseDestroy(r *http.Request) (bool, error) {
	value := strings.TrimSpace(r.Header.Get(api.HeaderDestroy))
	switch {
	case value == "", strings.EqualFold(value, "false"):
		return false, nil
	case strings.EqualFold(value, "true"):
		return true, nil
	default:
		return false, errors.ErrInvalidDestroy
	}
}

//===========================================================================
// Versions and ETags
//===========================================================================

// Returns the version in the If-Match header of the request, or nil if there is no
// If-Match header or if it is "*", which matches any current version of the object.
//
// Only a single strong ETag of a version is accepted: a weak ETag (W/"8.12") cannot
// be compared with the strong comparison that If-Match requires, and a list of ETags
// cannot be checked by a single write. ErrInvalidETag is returned for these and for
// a value that is not the ETag of a version.
func parseIfMatch(r *http.Request) (_ *lamport.Scalar, err error) {
	values := r.Header.Values(headerIfMatch)
	switch len(values) {
	case 0:
		return nil, nil
	case 1:
	default:
		return nil, errors.ErrInvalidETag
	}

	value := strings.TrimSpace(values[0])
	if value == "*" {
		return nil, nil
	}

	if len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
		return nil, errors.ErrInvalidETag
	}

	version := &lamport.Scalar{}
	if err = version.UnmarshalText([]byte(value[1 : len(value)-1])); err != nil {
		return nil, errors.ErrInvalidETag
	}
	return version, nil
}

//===========================================================================
// Object Responses
//===========================================================================

// Sets the headers that describe an object version from its metadata: the ETag, the
// modification and creation times, the object ID, and the schema, owner, and group if
// they are set. The content type and length are set by the caller, since they depend
// on how the object is written.
func setObjectHeaders(header http.Header, meta *metadata.Metadata) {
	if meta.Version != nil {
		header.Set(headerETag, meta.Version.Scalar.ETag())
	}

	if !meta.Modified.IsZero() {
		header.Set(headerLastModified, meta.Modified.UTC().Format(http.TimeFormat))
	}

	if !meta.Created.IsZero() {
		header.Set(api.HeaderCreated, meta.Created.UTC().Format(time.RFC3339Nano))
	}

	header.Set(api.HeaderObjectID, meta.ObjectID.String())

	if meta.Schema != nil {
		header.Set(api.HeaderSchema, meta.Schema.String())
	}

	if !meta.Owner.IsZero() {
		header.Set(api.HeaderOwner, meta.Owner.String())
	}

	if !meta.Group.IsZero() {
		header.Set(api.HeaderGroup, meta.Group.String())
	}
}

// Sets the object headers of the latest version of a deleted or destroyed object, its
// tombstone, so that a 410 reply shows when and at which version it was deleted. The
// headers are not set if the tombstone cannot be read; the reply is still a 410.
func setTombstoneHeaders(header http.Header, c *store.Collection, id ulid.ULID) {
	versions := c.Versions(id)
	defer versions.Release()

	if !versions.Next() {
		return
	}

	if meta, err := versions.Object().Metadata(); err == nil {
		setObjectHeaders(header, meta)
	}
}

// Writes the metadata of an object version with its object headers, in the
// negotiated content type (JSON by default, or lani).
func writeMetadata(w http.ResponseWriter, r *http.Request, code int, meta *metadata.Metadata) error {
	setObjectHeaders(w.Header(), meta)
	return render.Negotiate(r).Render(code, w, meta)
}

// Returns true if the client accepts the object as a lani frame: if any of the types
// in its Accept header is application/honu+lani. Otherwise the client receives the
// document, whatever its Accept header says, since the server cannot convert it.
func acceptsLani(r *http.Request) bool {
	for _, accept := range render.Accepted(r) {
		if contentType, err := mime.Parse(accept); err == nil && contentType == mime.HONU {
			return true
		}
	}
	return false
}

// Writes an object version with the status code, as its document by default or as a
// lani frame of the whole stored object (its metadata and its document) if the client
// accepts lani (see acceptsLani). The headers describe the version (see
// setObjectHeaders) and the content length is the length of the body. For a HEAD
// request, the same headers are written without the body.
//
// The object must be a copy that does not reference database memory (see
// Collection.Retrieve), since it is written after its metadata is decoded.
func writeObject(w http.ResponseWriter, r *http.Request, code int, obj object.Object) (err error) {
	var meta *metadata.Metadata
	if meta, err = obj.Metadata(); err != nil {
		return err
	}

	var data []byte
	if data, err = obj.Data(); err != nil {
		return err
	}

	header := w.Header()
	setObjectHeaders(header, meta)

	asLani := acceptsLani(r)
	switch {
	case asLani:
		header.Set(render.ContentType, laniContentType)
		header.Set(render.ContentLength, strconv.Itoa(lani.FrameSize(len(obj))))
	default:
		if meta.MIME != "" {
			header.Set(render.ContentType, meta.MIME)
		}
		header.Set(render.ContentLength, strconv.Itoa(len(data)))
	}

	w.WriteHeader(code)
	if r.Method == http.MethodHead {
		return nil
	}

	// The stored object is written as the frame without copying or decoding it.
	if asLani {
		_, err = lani.WriteFrame(w, obj)
		return err
	}

	_, err = w.Write(data)
	return err
}
