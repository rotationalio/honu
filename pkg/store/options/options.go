// Package options defines the options for store operations, so that the store and the
// iterators that implement its operations can share them without importing each other.
package options

import (
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/ulid"
)

// ListOptions configure which objects a listing yields and where it starts. A nil or
// zero valued ListOptions lists every live object from the start of the collection.
type ListOptions struct {
	// Start is the object ID to begin listing at, if it is not zero: a listing that
	// begins with Next yields objects whose ID is greater than or equal to Start, and a
	// listing that begins with Prev yields objects whose ID is less than or equal to
	// Start. First, Last, and Seek ignore Start.
	Start ulid.ULID

	// IncludeTombstones lists deleted objects, whose latest version is a tombstone,
	// except for destroyed objects (see IncludeDestroyed).
	IncludeTombstones bool

	// IncludeDestroyed lists destroyed objects, whose latest version is a destroy
	// marker. It supersedes IncludeTombstones: deleted objects are listed as well.
	IncludeDestroyed bool
}

// Match selects the objects that an index query yields by the value of the index's
// field. Set one kind of match: Value for an exact match, Prefix for a prefix match on
// a STRING or BLOB field, or Start and End for a range. A range includes Start and
// excludes End, and leaving either nil leaves that end of the range open. A nil or zero
// valued Match yields every object in the index.
//
// Values must have the Go type of the index's field type, such as int64 for an INT
// field or time.Time for a TIME field (see index.EncodeKey).
type Match struct {
	Value  any
	Prefix any
	Start  any
	End    any
}

// Validate returns a validation error if more than one kind of match is set: a value,
// a prefix, and a range, which is set if either Start or End is. The error names the
// fields of the kinds that are set, using the names of the query parameters of the
// index query route. A Match with no kinds set is valid and matches every object.
func (m *Match) Validate() error {
	fields := make([]string, 0, 3)
	if m.Value != nil {
		fields = append(fields, "value")
	}

	if m.Prefix != nil {
		fields = append(fields, "prefix")
	}

	switch {
	case m.Start != nil:
		fields = append(fields, "start")
	case m.End != nil:
		fields = append(fields, "end")
	}

	if len(fields) > 1 {
		return api.ValidationError(nil, api.OneOfTooMany(fields...))
	}
	return nil
}
