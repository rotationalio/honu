package api

import "go.rtnl.ai/honu/pkg/lani"

//go:generate msgp

// Replies are lani encodable so that the server can write them, including error
// replies, to clients that accept application/honu+lani.
var (
	_ lani.Encodable = (*Reply)(nil)
	_ lani.Decodable = (*Reply)(nil)
	_ lani.Encodable = (*StatusReply)(nil)
	_ lani.Decodable = (*StatusReply)(nil)
	_ lani.Encodable = (*DetailError)(nil)
	_ lani.Decodable = (*DetailError)(nil)
)

//===========================================================================
// Headers
//===========================================================================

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

//===========================================================================
// Top Level Requests and Responses
//===========================================================================

// Reply contains standard fields that are used for generic API responses and errors.
type Reply struct {
	Success     bool        `json:"success" msg:"success"`
	Error       string      `json:"error,omitempty" msg:"error,omitempty"`
	ErrorDetail ErrorDetail `json:"errors,omitempty" msg:"errors,omitzero"`
}

// Size returns the number of bytes that Encode writes for the reply.
func (r *Reply) Size() (s int) {
	// Success (bool) and Error
	s = 1 + sizeString(r.Error)

	// ErrorDetail is the length of the list followed by each detail error, which is
	// encoded as a struct (a not nil bool followed by the struct if it is not nil).
	s += lani.SizeUvarint(uint64(len(r.ErrorDetail)))
	for _, detail := range r.ErrorDetail {
		s += 1
		if detail != nil {
			s += detail.Size()
		}
	}
	return s
}

// Encode the reply as its success flag, its error, and its list of detail errors.
func (r *Reply) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeBool(r.Success); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(r.Error); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint64(uint64(len(r.ErrorDetail))); err != nil {
		return n + m, err
	}
	n += m

	for _, detail := range r.ErrorDetail {
		if m, err = e.EncodeStruct(detail); err != nil {
			return n + m, err
		}
		n += m
	}

	return n, nil
}

// Decode the reply in the order that Encode writes it.
func (r *Reply) Decode(d *lani.Decoder) (err error) {
	if r.Success, err = d.DecodeBool(); err != nil {
		return err
	}

	if r.Error, err = d.DecodeString(); err != nil {
		return err
	}

	var count uint64
	if count, err = d.DecodeUint64(); err != nil {
		return err
	}

	// An empty list decodes as nil, as it is in JSON where the field is omitted.
	r.ErrorDetail = nil
	if count > 0 {
		r.ErrorDetail = make(ErrorDetail, 0, preallocate(count))
		for range count {
			detail := &DetailError{}
			var isNil bool
			if isNil, err = d.DecodeStruct(detail); err != nil {
				return err
			}

			if isNil {
				detail = nil
			}
			r.ErrorDetail = append(r.ErrorDetail, detail)
		}
	}

	return nil
}

//===========================================================================
// Status Reply
//===========================================================================

// Returned on status requests.
type StatusReply struct {
	Status  string `json:"status" msg:"status"`
	Uptime  string `json:"uptime,omitempty" msg:"uptime,omitempty"`
	Version string `json:"version,omitempty" msg:"version,omitempty"`
}

// Size returns the number of bytes that Encode writes for the status reply.
func (s *StatusReply) Size() int {
	return sizeString(s.Status) + sizeString(s.Uptime) + sizeString(s.Version)
}

// Encode the status reply as its status, uptime, and version.
func (s *StatusReply) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	for _, field := range []string{s.Status, s.Uptime, s.Version} {
		if m, err = e.EncodeString(field); err != nil {
			return n + m, err
		}
		n += m
	}
	return n, nil
}

// Decode the status reply in the order that Encode writes it.
func (s *StatusReply) Decode(d *lani.Decoder) (err error) {
	if s.Status, err = d.DecodeString(); err != nil {
		return err
	}

	if s.Uptime, err = d.DecodeString(); err != nil {
		return err
	}

	if s.Version, err = d.DecodeString(); err != nil {
		return err
	}
	return nil
}

//===========================================================================
// Detail Error
//===========================================================================

type ErrorDetail []*DetailError

// IsZero reports whether there are no detail errors. msgp calls it for fields tagged
// omitzero, so that an empty list is omitted, as it is in JSON.
func (e ErrorDetail) IsZero() bool {
	return len(e) == 0
}

type DetailError struct {
	Field string `json:"field" msg:"field"`
	Error string `json:"error" msg:"error"`
}

// Size returns the number of bytes that Encode writes for the detail error.
func (e *DetailError) Size() int {
	return sizeString(e.Field) + sizeString(e.Error)
}

// Encode the detail error as its field followed by its error.
func (e *DetailError) Encode(enc *lani.Encoder) (n int, err error) {
	var m int
	if m, err = enc.EncodeString(e.Field); err != nil {
		return n + m, err
	}
	n += m

	if m, err = enc.EncodeString(e.Error); err != nil {
		return n + m, err
	}
	n += m

	return n, nil
}

// Decode the detail error in the order that Encode writes it.
func (e *DetailError) Decode(d *lani.Decoder) (err error) {
	if e.Field, err = d.DecodeString(); err != nil {
		return err
	}

	if e.Error, err = d.DecodeString(); err != nil {
		return err
	}
	return nil
}
