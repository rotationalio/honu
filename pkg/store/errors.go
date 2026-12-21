package store

import "go.rtnl.ai/honu/pkg/errors"

var (
	// ErrNameCollision is returned when a name derives the same ID as a different name
	// that is already stored.
	ErrNameCollision = errors.New("name has the same ID as a different stored name")

	// ErrWrongCollection is returned when a version is applied to a collection other than
	// the one the version belongs to.
	ErrWrongCollection = errors.New("the version belongs to a different collection")

	// ErrCollectionMismatch is returned when a collection version's ID is not derived from its name.
	ErrCollectionMismatch = errors.New("the collection ID does not match its name")

	// ErrNoVersion is returned when the metadata applied to an object has no version.
	ErrNoVersion = errors.New("the object metadata has no version")

	// ErrNotInCatalog is returned when a database has an open store but no live record
	// in the catalog of the system database.
	ErrNotInCatalog = errors.New("open database is not in the catalog")
)
