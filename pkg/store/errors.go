package store

import "go.rtnl.ai/honu/pkg/errors"

var (
	// ErrNameCollision is returned when a name derives the same ID as a different name
	// that is already stored.
	ErrNameCollision = errors.New("name has the same ID as a different stored name")

	// ErrNotInCatalog is returned when a database has an open store but no live record
	// in the catalog of the system database.
	ErrNotInCatalog = errors.New("open database is not in the catalog")
)
