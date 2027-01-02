// Package options defines the options for store operations, so that the store and the
// iterators that implement its operations can share them without importing each other.
package options

import (
	"net/url"
	"strconv"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/object"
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

// ParseListOptions parses the options of an object list from the query of a request:
// start is the object ID to begin the list at, and tombstones and destroyed are flags
// that include deleted and destroyed objects (see strconv.ParseBool). ValidationErrors
// list every parameter that cannot be parsed; errors.Is reports ErrInvalidObjectID for
// start and ErrInvalidListFlag for a flag that is not true or false.
func ParseListOptions(query url.Values) (opts *ListOptions, err error) {
	var fields []*errors.FieldError
	opts = &ListOptions{}
	if start := query.Get("start"); start != "" {
		if opts.Start, err = object.ParseID(start); err != nil {
			fields = append(fields, errors.InvalidField("start", err))
		}
	}

	flags := []struct {
		name  string
		value *bool
	}{
		{name: "tombstones", value: &opts.IncludeTombstones},
		{name: "destroyed", value: &opts.IncludeDestroyed},
	}

	for _, flag := range flags {
		if value := query.Get(flag.name); value != "" {
			if *flag.value, err = strconv.ParseBool(value); err != nil {
				fields = append(fields, errors.InvalidField(flag.name, errors.ErrInvalidListFlag))
			}
		}
	}

	if err = errors.ValidationError(nil, fields...); err != nil {
		return nil, err
	}
	return opts, nil
}

// ParseNoData returns true if the query of a request has data=false, which sends
// objects without their documents. A query without data, or with data=true, sends the
// documents. ValidationErrors are returned if data is not true or false (see
// strconv.ParseBool); errors.Is reports ErrInvalidDataFlag.
func ParseNoData(query url.Values) (_ bool, err error) {
	value := query.Get("data")
	if value == "" {
		return false, nil
	}

	var data bool
	if data, err = strconv.ParseBool(value); err != nil {
		return false, errors.ValidationError(nil, errors.InvalidField("data", errors.ErrInvalidDataFlag))
	}
	return !data, nil
}

// Match selects the objects that an index query yields by the value of the index's
// field. Set one kind of match: Value for an exact match, Prefix for a prefix match on
// a STRING or BLOB field, or Start and End for a range. A range includes Start and
// excludes End, and leaving either nil leaves that end of the range open. A nil or zero
// valued Match yields every object in the index.
//
// Values must have the Go type of the index's field type, such as int64 for an INT
// field or time.Time for a TIME field (see index.EncodeIndexKey).
type Match struct {
	Value  any
	Prefix any
	Start  any
	End    any
}

// ParseMatch parses the match of an index query from the query of a request. The
// parameters are value for an exact match, prefix for a prefix match, and start and end
// for a range, each in the text form of the index's field type (see index.ParseValue).
// A query without any of them matches every object in the index.
//
// An IndexError wrapping ErrIndexLookup is returned for a value that cannot be parsed
// as the field type or a prefix on a field that has no prefixes (only STRING and BLOB
// fields do), and the ValidationErrors of the match if the query sets more than one
// kind of match.
func ParseMatch(query url.Values, idx *metadata.Index) (_ *Match, err error) {
	match := &Match{}
	params := []struct {
		name  string
		value *any
	}{
		{name: "value", value: &match.Value},
		{name: "prefix", value: &match.Prefix},
		{name: "start", value: &match.Start},
		{name: "end", value: &match.End},
	}

	for _, param := range params {
		if !query.Has(param.name) {
			continue
		}

		if *param.value, err = index.ParseValue(idx.Field.Type, query.Get(param.name)); err != nil {
			return nil, errors.Index(idx.Name, errors.ErrIndexLookup, err)
		}
	}

	if err = match.Validate(); err != nil {
		return nil, err
	}

	if match.Prefix != nil && idx.Field.Type != metadata.StringField && idx.Field.Type != metadata.BlobField {
		return nil, errors.Index(idx.Name, errors.ErrIndexLookup, index.ErrNoPrefix)
	}
	return match, nil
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
		return errors.ValidationError(nil, errors.OneOfTooMany(fields...))
	}
	return nil
}
