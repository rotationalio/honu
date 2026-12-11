package api

import "context"

//go:generate msgp

//===========================================================================
// Service Interface
//===========================================================================

// Client defines the service interface for interacting with the HonuDB service.
type Client interface {
	Status(context.Context) (*StatusReply, error)
}

//===========================================================================
// Top Level Requests and Responses
//===========================================================================

// Reply contains standard fields that are used for generic API responses and errors.
type Reply struct {
	Success     bool        `json:"success" msg:"success"`
	Error       string      `json:"error,omitempty" msg:"error,omitempty"`
	ErrorDetail ErrorDetail `json:"errors,omitempty" msg:"errors,omitempty"`
}

// Returned on status requests.
type StatusReply struct {
	Status  string `json:"status" msg:"status"`
	Uptime  string `json:"uptime,omitempty" msg:"uptime,omitempty"`
	Version string `json:"version,omitempty" msg:"version,omitempty"`
}

// Honu headers carry object metadata in requests and responses. An object's version
// is its ETag (e.g. "8.12") and its MIME type is the Content-Type of its document, so
// they have no Honu headers. On Create and Update, the schema, owner, and group
// headers set those fields of the new version; on Update, a field whose header is not
// sent keeps its value from the latest version.
const (
	HeaderObjectID = "Honu-Object-ID" // the object ID (a ULID), also used on Create to supply the ID
	HeaderCreated  = "Honu-Created"   // when the object was created, in RFC 3339 format
	HeaderDestroy  = "Honu-Destroy"   // true on DELETE to destroy the object's history
	HeaderCount    = "Honu-Count"     // the number of live objects in a collection
	HeaderSchema   = "Honu-Schema"    // the schema of the document, as name@major.minor.patch
	HeaderOwner    = "Honu-Owner"     // the owner of the object (a ULID)
	HeaderGroup    = "Honu-Group"     // the group of the object (a ULID)
)

// Frame kinds mark each frame of a lani stream (such as a list of objects or the
// versions of an object): each lani frame is preceded by its one byte kind, so that
// stored objects can be written as they are. Every stream, in lani or in
// newline-delimited JSON, ends with one status frame, so a stream without one was cut
// short.
const (
	FrameObject byte = 0x01 // an object, written as the stored object
	FrameStatus byte = 0x02 // the final status of the stream
)

// StreamStatus is the final frame of every streamed list. Code is the HTTP status code
// of the stream as a whole: 200 if every object was sent, or the status of the error
// that ended the stream early, with the error in Message. Count is the number of
// objects that were sent before the status frame.
type StreamStatus struct {
	Code    int    `json:"code" msg:"code"`
	Message string `json:"message,omitempty" msg:"message,omitempty"`
	Count   uint64 `json:"count" msg:"count"`
}

// RestoreRequest is the body of a request to restore an earlier version of an object.
// The version is formatted as PID.VID (e.g. 8.12), the same as the ETag of the object.
type RestoreRequest struct {
	Version string `json:"version" msg:"version"`
}

// CountReply is returned by the count of the live objects in a collection.
type CountReply struct {
	Count uint64 `json:"count" msg:"count"`
}

//===========================================================================
// Detail Error
//===========================================================================

type ErrorDetail []*DetailError

type DetailError struct {
	Field string `json:"field" msg:"field"`
	Error string `json:"error" msg:"error"`
}
