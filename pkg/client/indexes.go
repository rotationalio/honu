package client

import (
	"context"
	"iter"
	"net/http"
	"net/url"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
)

// IndexQuery selects the objects that QueryIndex yields by the value of the index's
// field. Set one kind of match: Value for an exact match, Prefix for a prefix match on
// a STRING or BLOB field, or Start and End for a range, which includes Start and
// excludes End; leaving either nil leaves that end of the range open. A nil or zero
// valued query yields every object in the index.
//
// Values must have the Go type of the index's field type: string, []byte, ulid.ULID,
// uuid.UUID, int64, uint64, float64, time.Time, or bool (see index.FormatValue).
type IndexQuery struct {
	Value  any
	Prefix any
	Start  any
	End    any

	// NoData yields the metadata of each object without its document.
	NoData bool
}

// Indexes are identified by their ID (a ULID string) or by their name, which the server
// tells apart, in the same way as collections.

// ListIndexes returns the indexes of the collection with the ID or name.
func (s *APIv1) ListIndexes(ctx context.Context, collectionID string) (out []*metadata.Index, err error) {
	var path string
	if path, err = s.indexesPath(collectionID); err != nil {
		return nil, err
	}

	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodGet, path, nil, nil); err != nil {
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
	var path string
	if path, err = s.indexesPath(collectionID); err != nil {
		return nil, err
	}

	out = &metadata.Index{}
	if err = s.Create(ctx, path, in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// RetrieveIndex returns the index with the ID or name of the collection with the ID or
// name.
func (s *APIv1) RetrieveIndex(ctx context.Context, collectionID, indexID string) (out *metadata.Index, err error) {
	var path string
	if path, err = s.indexPath(collectionID, indexID); err != nil {
		return nil, err
	}

	out = &metadata.Index{}
	if err = s.Retrieve(ctx, path, out); err != nil {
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

	var path string
	if path, err = s.indexPath(collectionID, identifier); err != nil {
		return nil, err
	}

	out = &metadata.Index{}
	if err = s.Update(ctx, path, in, out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteIndex drops the index with the ID or name from the collection with the ID or
// name, deleting its entries.
func (s *APIv1) DeleteIndex(ctx context.Context, collectionID, indexID string) error {
	var (
		path string
		err  error
	)
	if path, err = s.indexPath(collectionID, indexID); err != nil {
		return err
	}

	return s.Delete(ctx, path)
}

// Reindex rebuilds the index with the ID or name of the collection from the stored
// documents, or every index of the collection if indexID is empty. It is for repairing
// lost or corrupted index entries; the replica holds the database's write transaction
// until the rebuild finishes, so writes to every collection of the database wait for it.
func (s *APIv1) Reindex(ctx context.Context, collectionID, indexID string) (err error) {
	var path string
	if indexID == "" {
		path, err = s.indexesPath(collectionID)
	} else {
		path, err = s.indexPath(collectionID, indexID)
	}

	if err != nil {
		return err
	}
	path += "/reindex"

	var req *http.Request
	if req, err = s.NewRequest(ctx, http.MethodPost, path, nil, nil); err != nil {
		return err
	}

	if _, err = s.Do(req, nil, true); err != nil {
		return err
	}
	return nil
}

// QueryIndex returns an iterator over the objects that match the query in the index
// with the ID or name of the collection, in index order: by value, then by object ID
// for objects that share a value. The iteration is the same as for ListObjects: the
// request is sent when it begins, the stream is closed when it ends or the caller stops
// early, and it ends with an error, yielded with a nil object, if the request fails or
// the stream does not end with its status frame.
//
// A value whose Go type cannot be written as an index value ends the iteration with
// index.ErrFormatValue before the request is sent. A value that cannot be used with the
// index, such as a string in an INT index, or a query that sets more than one kind of
// match, is a 400 *errors.StatusError.
func (s *APIv1) QueryIndex(ctx context.Context, collectionID, indexID string, query *IndexQuery) iter.Seq2[*Object, error] {
	var (
		path   string
		params url.Values
		err    error
	)
	if params, err = query.params(); err != nil {
		return errSeq(err)
	}

	if path, err = s.indexPath(collectionID, indexID); err != nil {
		return errSeq(err)
	}

	return s.streamObjects(ctx, path+"/obj", &params)
}

// LookupUnique returns the object that has the value in the UNIQUE index with the ID or
// name of the collection, or a 404 *errors.StatusError (errors.ErrNotFound) if no live
// object has the value. On an index that is not UNIQUE, it returns the first of the
// objects that have the value, in object ID order.
func (s *APIv1) LookupUnique(ctx context.Context, collectionID, indexID string, value any) (_ *Object, err error) {
	for obj, err := range s.QueryIndex(ctx, collectionID, indexID, &IndexQuery{Value: value}) {
		// Returning stops the iteration, which closes the stream.
		return obj, err
	}
	return nil, errors.ErrNotFound
}

// Returns the query parameters of the index query.
func (q *IndexQuery) params() (params url.Values, err error) {
	params = url.Values{}
	if q == nil {
		return params, nil
	}

	values := []struct {
		name  string
		value any
	}{
		{"value", q.Value}, {"prefix", q.Prefix}, {"start", q.Start}, {"end", q.End},
	}

	for _, v := range values {
		if v.value == nil {
			continue
		}

		var text string
		if text, err = index.FormatValue(v.value); err != nil {
			return nil, errors.Fmt("%s: %w", v.name, err)
		}
		params.Set(v.name, text)
	}

	if q.NoData {
		params.Set("data", "false")
	}
	return params, nil
}

// Returns the path of the indexes of the collection with the ID or name.
func (s *APIv1) indexesPath(collectionID string) (path string, err error) {
	if path, err = s.collectionPath(collectionID); err != nil {
		return "", err
	}
	return path + "/idx", nil
}

// Returns the path of the index with the ID or name in the collection with the ID or
// name.
func (s *APIv1) indexPath(collectionID, indexID string) (path string, err error) {
	if path, err = s.indexesPath(collectionID); err != nil {
		return "", err
	}
	return path + "/" + url.PathEscape(indexID), nil
}
