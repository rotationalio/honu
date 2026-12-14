package client

import (
	"context"
	"net/http"
	"net/url"

	"go.rtnl.ai/honu/pkg/metadata"
)

// Indexes are identified by their ID (a ULID string) or by their name, which the server
// tells apart, in the same way as collections.

// ListIndexes returns the indexes of the collection with the ID or name.
func (s *APIv1) ListIndexes(ctx context.Context, collectionID string) (out []*metadata.Index, err error) {
	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, indexesPath(collectionID), nil, nil); err != nil {
		return nil, err
	}

	list := &frameList[metadata.Index, *metadata.Index]{}
	if _, err = s.Do(req, list, true); err != nil {
		return nil, err
	}
	return *list, nil
}

// CreateIndex adds the index to the collection with the ID or name, and returns it with
// the ID that the replica derived from the collection ID and the index name; the index
// must not have an ID. The replica fills the index from the objects that the
// collection already holds. If an object cannot be indexed, such as a second object
// with the value of a UNIQUE index (409), the index is not created.
func (s *APIv1) CreateIndex(ctx context.Context, collectionID string, in *metadata.Index) (out *metadata.Index, err error) {
	out = &metadata.Index{}
	if err = s.Create(ctx, indexesPath(collectionID), in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// RetrieveIndex returns the index with the ID or name of the collection with the ID or
// name.
func (s *APIv1) RetrieveIndex(ctx context.Context, collectionID, indexID string) (out *metadata.Index, err error) {
	out = &metadata.Index{}
	if err = s.Retrieve(ctx, indexPath(collectionID, indexID), out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateIndex checks an update to the index, identified by its ID if it is set and by
// its name otherwise, and returns the index as the replica stores it. The ID, name,
// type, field, and ref of an index cannot be changed, so the update fails with a 400
// listing each attribute that differs from the stored index; attributes left at their
// zero value are not compared.
func (s *APIv1) UpdateIndex(ctx context.Context, collectionID string, in *metadata.Index) (out *metadata.Index, err error) {
	identifier := in.Name
	if !in.ID.IsZero() {
		identifier = in.ID.String()
	}

	out = &metadata.Index{}
	if err = s.Update(ctx, indexPath(collectionID, identifier), in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteIndex drops the index with the ID or name from the collection with the ID or
// name, deleting its entries.
func (s *APIv1) DeleteIndex(ctx context.Context, collectionID, indexID string) error {
	return s.Delete(ctx, indexPath(collectionID, indexID))
}

// Reindex rebuilds the index with the ID or name of the collection from the stored
// documents, or every index of the collection if indexID is empty. It is for repairing
// lost or corrupted index entries; the replica holds its write transaction until the
// rebuild finishes, so writes to every collection wait for it.
func (s *APIv1) Reindex(ctx context.Context, collectionID, indexID string) (err error) {
	path := indexesPath(collectionID) + "/reindex"
	if indexID != "" {
		path = indexPath(collectionID, indexID) + "/reindex"
	}

	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodPost, path, nil, nil); err != nil {
		return err
	}

	if _, err = s.Do(req, nil, true); err != nil {
		return err
	}
	return nil
}

// Returns the path of the indexes of the collection with the ID or name.
func indexesPath(collectionID string) string {
	return collectionPath(collectionID) + "/indexes"
}

// Returns the path of the index with the ID or name in the collection with the ID or
// name.
func indexPath(collectionID, indexID string) string {
	return indexesPath(collectionID) + "/" + url.PathEscape(indexID)
}
