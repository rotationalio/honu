// Package options defines the options for store operations, so that the store and the
// iterators that implement its operations can share them without importing each other.
package options

import "go.rtnl.ai/ulid"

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
