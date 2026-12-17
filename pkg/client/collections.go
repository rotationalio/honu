package client

import (
	"context"
	"net/http"
	"net/url"

	"go.rtnl.ai/honu/pkg/metadata"
)

// Collections are identified by their ID (a ULID string) or by their name, which the
// server tells apart; names may only contain letters, digits, underscores, and dashes,
// so they are safe in the path of a request.

// ListCollections returns the metadata of every collection in the client's database.
func (s *APIv1) ListCollections(ctx context.Context) (out []*metadata.Collection, err error) {
	var path string
	if path, err = s.collectionsPath(); err != nil {
		return nil, err
	}

	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, path, nil, nil); err != nil {
		return nil, err
	}

	list := &frameList[metadata.Collection, *metadata.Collection]{}
	if _, err = s.Do(req, list, true); err != nil {
		return nil, err
	}
	return *list, nil
}

// CreateCollection creates the collection and returns its metadata as the replica
// stored it, with its ID and first version.
func (s *APIv1) CreateCollection(ctx context.Context, in *metadata.Collection) (out *metadata.Collection, err error) {
	var path string
	if path, err = s.collectionsPath(); err != nil {
		return nil, err
	}

	out = &metadata.Collection{}
	if err = s.Create(ctx, path, in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// RetrieveCollection returns the metadata of the collection with the ID or name. The
// IfNoneMatch option makes it return ErrNotModified if the ETag matches.
func (s *APIv1) RetrieveCollection(ctx context.Context, collectionID string, opts ...RequestOption) (out *metadata.Collection, err error) {
	var path string
	if path, err = s.collectionPath(collectionID); err != nil {
		return nil, err
	}

	out = &metadata.Collection{}
	if err = s.Retrieve(ctx, path, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateCollection updates the metadata of the collection, identified by its ID if it
// is set and by its name otherwise, and returns its new version. The name of a
// collection cannot be changed, since its ID is derived from its name.
func (s *APIv1) UpdateCollection(ctx context.Context, in *metadata.Collection) (out *metadata.Collection, err error) {
	identifier := in.Name
	if !in.ID.IsZero() {
		identifier = in.ID.String()
	}

	var path string
	if path, err = s.collectionPath(identifier); err != nil {
		return nil, err
	}

	out = &metadata.Collection{}
	if err = s.Update(ctx, path, in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteCollection drops the collection with the ID or name, deleting its objects and
// its indexes.
func (s *APIv1) DeleteCollection(ctx context.Context, collectionID string) (err error) {
	var path string
	if path, err = s.collectionPath(collectionID); err != nil {
		return err
	}

	var req *http.Request
	params := &url.Values{"operation": {"drop"}}
	if req, err = s.NewRequest(ctx, http.MethodDelete, path, nil, params); err != nil {
		return err
	}

	if _, err = s.Do(req, nil, true); err != nil {
		return err
	}
	return nil
}

// Returns the path of the collections of the client's database, or ErrNoDatabase if
// the DSN of the client does not name a database.
func (s *APIv1) collectionsPath() (string, error) {
	if s.database == "" {
		return "", ErrNoDatabase
	}
	return databasePath(s.database) + "/clct", nil
}

// Returns the path of the collection with the ID or name.
func (s *APIv1) collectionPath(collectionID string) (path string, err error) {
	if path, err = s.collectionsPath(); err != nil {
		return "", err
	}
	return path + "/" + url.PathEscape(collectionID), nil
}
