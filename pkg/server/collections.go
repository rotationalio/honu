package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

func (s *Server) ListCollections(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var collections []*metadata.Collection
	if collections, err = db.Collections(); err != nil {
		return err
	}

	// The list is an array in JSON and a stream of frames in lani. An empty list is
	// rendered as an empty JSON array rather than null.
	if collections == nil {
		collections = make([]*metadata.Collection, 0)
	}
	return render.Negotiate(r).Render(http.StatusOK, w, render.Frames[*metadata.Collection](collections))
}

func (s *Server) CreateCollection(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	collection := &metadata.Collection{}
	if err = mime.Bind(w, r, collection); err != nil {
		return err
	}

	// The store validates the collection again; validating it here reports every
	// invalid field before the store is involved.
	if err = collection.Validate(); err != nil {
		return err
	}

	if err = db.New(collection); err != nil {
		return err
	}

	setCollectionHeaders(w.Header(), collection)
	return render.Negotiate(r).Render(http.StatusCreated, w, collection)
}

// RetrieveCollection writes the metadata of the collection with its ETag, or 304 with
// no body if If-None-Match matches the ETag. A HEAD request also receives the number of
// live objects in the collection in the Honu-Count header; GET does not, so that it does
// not have to scan the collection to count its objects.
func (s *Server) RetrieveCollection(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	// Attempt to parse the identifier as a ULID first, otherwise use it as a name string.
	var collection *metadata.Collection
	if collection, err = db.Collection(parseIdentifier(r.PathValue("clct"))); err != nil {
		return err
	}

	// A 304 reply does not count the objects, so that it costs no scan.
	setCollectionHeaders(w.Header(), collection)
	if notModified(w, r) {
		return nil
	}

	if r.Method == http.MethodHead {
		var count uint64
		if count, err = s.countObjects(r); err != nil {
			return err
		}
		w.Header().Set(api.HeaderCount, strconv.FormatUint(count, 10))
	}

	return render.Negotiate(r).Render(http.StatusOK, w, collection)
}

func (s *Server) UpdateCollection(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	// Attempt to parse the identifier as a ULID first, otherwise use it as a name string.
	identifier := parseIdentifier(r.PathValue("clct"))

	// Parse the collection metadata from the request body, with its names in canonical
	// form so that they can be compared with the identifier.
	collection := &metadata.Collection{}
	if err = mime.Bind(w, r, collection); err != nil {
		return err
	}
	collection.Canonicalize()

	// Ensure that the URL param is on the collection object if missing or that it matches.
	switch id := identifier.(type) {
	case ulid.ULID:
		if !collection.ID.IsZero() && !collection.ID.Equals(id) {
			return errors.ErrIDMismatch
		}
		collection.ID = id
	case string:
		// A different name in the body is a rename, which is not allowed because the
		// collection ID is derived from the name. A rename by ID is rejected by Modify.
		if collection.Name != "" && collection.Name != id {
			return errors.ErrNameImmutable
		}
		collection.Name = id
	}

	// NOTE: collection validation happens at the database layer.
	if err = db.Modify(collection); err != nil {
		return err
	}

	setCollectionHeaders(w.Header(), collection)
	return render.Negotiate(r).Render(http.StatusOK, w, collection)
}

func (s *Server) DeleteCollection(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	// Parse the operation from the query parameters
	var params url.Values
	if params, err = url.ParseQuery(r.URL.RawQuery); err != nil {
		return errors.Status(http.StatusBadRequest, "invalid query parameters")
	}

	// Attempt to parse the identifier as a ULID first, otherwise use it as a name string.
	identifier := parseIdentifier(r.PathValue("clct"))

	switch strings.ToLower(strings.TrimSpace(params.Get("operation"))) {
	case "drop":
		if err = db.Drop(identifier); err != nil {
			return err
		}
	case "truncate":
		// TODO: truncate is deferred past v1; the store returns ErrNotImplemented.
		if err = db.Truncate(identifier); err != nil {
			return err
		}
	case "":
		return errors.Status(http.StatusBadRequest, "missing operation parameter")
	default:
		return errors.Status(http.StatusBadRequest, "invalid operation parameter")
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Sets the ETag of the collection, the version of its metadata.
func setCollectionHeaders(header http.Header, collection *metadata.Collection) {
	if collection.Version != nil {
		header.Set(headerETag, collection.Version.Scalar.ETag())
	}
}

// ListIndexes writes the indexes of the collection: a JSON array, or a stream of lani
// frames.
func (s *Server) ListIndexes(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var collection *metadata.Collection
	if collection, err = db.Collection(parseIdentifier(r.PathValue("clct"))); err != nil {
		return err
	}

	// An empty list is rendered as an empty JSON array rather than null.
	indexes := collection.Indexes
	if indexes == nil {
		indexes = make([]*metadata.Index, 0)
	}
	return render.Negotiate(r).Render(http.StatusOK, w, render.Frames[*metadata.Index](indexes))
}

// CreateIndex adds the index in the request body to the collection and backfills it
// from the objects that the collection already holds. The store derives the index ID,
// so the body must not set one. The reply is 201 with the created index; an object
// that cannot be indexed fails the request (409 for a unique violation) and leaves no
// index behind.
func (s *Server) CreateIndex(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	idx := &metadata.Index{}
	if err = mime.Bind(w, r, idx); err != nil {
		return err
	}

	if !idx.ID.IsZero() {
		return errors.ErrCreateID
	}

	// The store validates the index again; validating it here reports every invalid
	// field before the store is involved.
	if err = idx.Validate(); err != nil {
		return err
	}

	if err = db.CreateIndex(parseIdentifier(r.PathValue("clct")), idx); err != nil {
		return err
	}

	return render.Negotiate(r).Render(http.StatusCreated, w, idx)
}

// RetrieveIndex writes the index of the collection, identified by its ID or name.
func (s *Server) RetrieveIndex(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var idx *metadata.Index
	err = db.View(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}

		idx, err = c.Index(parseIdentifier(r.PathValue("idx")))
		return err
	})
	if err != nil {
		return err
	}

	return render.Negotiate(r).Render(http.StatusOK, w, idx)
}

// UpdateIndex checks the index in the request body against the stored index, which
// is identified by its ID or name, and writes the stored index. The ID, name, type,
// field, and ref of an index cannot be changed (400), and attributes left out of the
// body are not compared.
func (s *Server) UpdateIndex(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	idx := &metadata.Index{}
	if err = mime.Bind(w, r, idx); err != nil {
		return err
	}

	identifier := parseIdentifier(r.PathValue("idx"))
	if id, ok := identifier.(ulid.ULID); ok && !idx.ID.IsZero() && !idx.ID.Equals(id) {
		return errors.ErrIDMismatch
	}

	if err = db.UpdateIndex(parseIdentifier(r.PathValue("clct")), identifier, idx); err != nil {
		return err
	}

	return render.Negotiate(r).Render(http.StatusOK, w, idx)
}

// DeleteIndex drops the index of the collection, identified by its ID or name, and
// deletes its entries. The reply is 204 with no body.
func (s *Server) DeleteIndex(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	collection := parseIdentifier(r.PathValue("clct"))
	if err = db.DropIndex(collection, parseIdentifier(r.PathValue("idx"))); err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Reindex rebuilds the index of the collection named by the idx path value, or
// every index of the collection if the route has no idx, from the stored
// documents. It is for repairing index entries. The reply is 204 with no body.
func (s *Server) Reindex(w http.ResponseWriter, r *http.Request) (err error) {
	var db *store.Store
	if db, err = s.database(r); err != nil {
		return err
	}

	var index any
	if value := r.PathValue("idx"); value != "" {
		index = parseIdentifier(value)
	}

	if err = db.Reindex(parseIdentifier(r.PathValue("clct")), index); err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Returns a ULID from the path value, otherwise returns the path value as a name in its
// canonical form (see metadata.CanonicalName).
func parseIdentifier(value string) any {
	if id, err := ulid.Parse(value); err == nil {
		return id
	}
	return metadata.CanonicalName(value)
}
