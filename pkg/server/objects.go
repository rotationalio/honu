package server

import (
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
// Versions and ETags
//===========================================================================

// Returns the ETag of an object version: the version in the form PID.VID as a strong,
// quoted entity tag, e.g. "8.12".
func formatETag(version lamport.Scalar) string {
	return strconv.Quote(version.String())
}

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

// Parses a version in a request path, in the form PID.VID. ErrInvalidVersion is
// returned if the version cannot be parsed.
func parseVersion(value string) (version lamport.Scalar, err error) {
	if err = version.UnmarshalText([]byte(value)); err != nil {
		return lamport.Scalar{}, errors.ErrInvalidVersion
	}
	return version, nil
}

// Parses an object ID in a request path or header. Object IDs are always ULIDs (a
// caller that supplies its own 16 byte ID, such as a UUID, sends it as a ULID string).
// ErrInvalidObjectID is returned if the ID cannot be parsed or is zero.
func parseObjectID(value string) (id ulid.ULID, err error) {
	if id, err = ulid.Parse(value); err != nil || id.IsZero() {
		return ulid.Zero, errors.ErrInvalidObjectID
	}
	return id, nil
}

//===========================================================================
// Object Responses
//===========================================================================

// Sets the headers that describe an object version from its metadata: the ETag, the
// modification and creation times, the object ID, and the content type of its
// document. The content type is omitted if the version has no MIME type, such as a
// tombstone. The content length is set by the caller, since it depends on how the
// object is written.
func setObjectHeaders(header http.Header, meta *metadata.Metadata) {
	if meta.Version != nil {
		header.Set(headerETag, formatETag(meta.Version.Scalar))
	}

	if !meta.Modified.IsZero() {
		header.Set(headerLastModified, meta.Modified.UTC().Format(http.TimeFormat))
	}

	if !meta.Created.IsZero() {
		header.Set(api.HeaderCreated, meta.Created.UTC().Format(time.RFC3339Nano))
	}

	header.Set(api.HeaderObjectID, meta.ObjectID.String())

	if meta.MIME != "" {
		header.Set(render.ContentType, meta.MIME)
	}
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
	if asLani {
		header.Set(render.ContentType, laniContentType)
		header.Set(render.ContentLength, strconv.Itoa(lani.FrameSize(len(obj))))
	} else {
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
