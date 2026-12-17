package client

import (
	"context"
	"net/http"
	"net/url"

	"go.rtnl.ai/honu/pkg/metadata"
)

const databasesEP = "/v1/db"

// Databases are identified by their name, which is matched in its canonical form (see
// metadata.CanonicalName). The database methods work whether or not the DSN of the
// client names a database, and can manage databases other than the DSN's. The honu
// system database is not listed and cannot be created, retrieved, or dropped.

// ListDatabases returns the metadata of every database on the replica.
func (s *APIv1) ListDatabases(ctx context.Context) (out []*metadata.Database, err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, databasesEP, nil, nil); err != nil {
		return nil, err
	}

	list := &frameList[metadata.Database, *metadata.Database]{}
	if _, err = s.Do(req, list, true); err != nil {
		return nil, err
	}
	return *list, nil
}

// CreateDatabase creates the database, with no collections, and returns its metadata
// as the replica stored it, with its canonical name, ID, and first version. The
// database must not have an ID. The error is a 409 *errors.StatusError if the name is
// in use, and a 400 if the name is invalid or reserved.
func (s *APIv1) CreateDatabase(ctx context.Context, in *metadata.Database) (out *metadata.Database, err error) {
	out = &metadata.Database{}
	if err = s.Create(ctx, databasesEP, in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// RetrieveDatabase returns the metadata of the database with the name. The error is a
// 404 *errors.StatusError if the database does not exist, and ErrNotModified if the
// IfNoneMatch option matches its ETag.
func (s *APIv1) RetrieveDatabase(ctx context.Context, name string, opts ...RequestOption) (out *metadata.Database, err error) {
	out = &metadata.Database{}
	if err = s.Retrieve(ctx, databasePath(name), out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

// DropDatabase drops the database with the name and all of its collections. The error
// is a 404 *errors.StatusError if the database does not exist.
func (s *APIv1) DropDatabase(ctx context.Context, name string) error {
	return s.Delete(ctx, databasePath(name))
}

// Returns the path of the database with the name.
func databasePath(name string) string {
	return databasesEP + "/" + url.PathEscape(name)
}
