package api

import (
	"go.rtnl.ai/honu/pkg/lani"
)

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
// Reply
//===========================================================================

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
// Detail Error
//===========================================================================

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

//===========================================================================
// Status Reply
//===========================================================================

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
// Helpers
//===========================================================================

// Returns the number of bytes that lani.Encoder.EncodeString writes for s: the uvarint
// length prefix followed by the bytes of the string.
func sizeString(s string) int {
	return lani.SizeUvarint(uint64(len(s))) + len(s)
}

// Returns the number of detail errors to preallocate for a list whose length was read
// from the data. The length is untrusted, so it is capped to prevent corrupt or
// malicious data from forcing a large allocation; the list grows as it is decoded.
func preallocate(n uint64) int {
	return int(min(n, maxPreallocate))
}

const maxPreallocate = 64
