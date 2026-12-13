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
	"go.rtnl.ai/ulid"
)

func (s *Server) ListCollections(w http.ResponseWriter, r *http.Request) (err error) {
	var collections []*metadata.Collection
	if collections, err = s.db.Collections(); err != nil {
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
	collection := &metadata.Collection{}
	if err = mime.Bind(w, r, collection); err != nil {
		return err
	}

	// The store validates the collection again; validating it here reports every
	// invalid field before the store is involved.
	if err = collection.Validate(); err != nil {
		return err
	}

	if err = s.db.New(collection); err != nil {
		return err
	}

	return render.Negotiate(r).Render(http.StatusCreated, w, collection)
}

// RetrieveCollection writes the metadata of the collection. A HEAD request also
// receives the number of live objects in the collection in the Honu-Count header; GET
// does not, so that it does not have to scan the collection to count its objects.
func (s *Server) RetrieveCollection(w http.ResponseWriter, r *http.Request) (err error) {
	if r.Method == http.MethodHead {
		var count uint64
		if count, err = s.countObjects(r); err != nil {
			return err
		}
		w.Header().Set(api.HeaderCount, strconv.FormatUint(count, 10))
	}

	// Attempt to parse the identifier as a ULID first, otherwise use it as a name string.
	var collection *metadata.Collection
	if collection, err = s.db.Collection(parseIdentifier(r.PathValue("collectionID"))); err != nil {
		return err
	}

	return render.Negotiate(r).Render(http.StatusOK, w, collection)
}

func (s *Server) UpdateCollection(w http.ResponseWriter, r *http.Request) (err error) {
	// Attempt to parse the identifier as a ULID first, otherwise use it as a name string.
	identifier := parseIdentifier(r.PathValue("collectionID"))

	// Parse the collection metadata from the request body.
	collection := &metadata.Collection{}
	if err = mime.Bind(w, r, collection); err != nil {
		return err
	}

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
	if err = s.db.Modify(collection); err != nil {
		return err
	}

	return render.Negotiate(r).Render(http.StatusOK, w, collection)
}

func (s *Server) DeleteCollection(w http.ResponseWriter, r *http.Request) (err error) {
	// Parse the operation from the query parameters
	var params url.Values
	if params, err = url.ParseQuery(r.URL.RawQuery); err != nil {
		return errors.Status(http.StatusBadRequest, "invalid query parameters")
	}

	// Attempt to parse the identifier as a ULID first, otherwise use it as a name string.
	identifier := parseIdentifier(r.PathValue("collectionID"))

	switch strings.ToLower(strings.TrimSpace(params.Get("operation"))) {
	case "drop":
		if err = s.db.Drop(identifier); err != nil {
			return err
		}
	case "truncate":
		// TODO: truncate is deferred past v1; the store returns ErrNotImplemented.
		if err = s.db.Truncate(identifier); err != nil {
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

// TODO(sc-42040): implement the index handlers.
func (s *Server) ListIndexes(w http.ResponseWriter, r *http.Request) error {
	return errors.ErrNotImplemented
}

func (s *Server) CreateIndex(w http.ResponseWriter, r *http.Request) error {
	return errors.ErrNotImplemented
}

func (s *Server) RetrieveIndex(w http.ResponseWriter, r *http.Request) error {
	return errors.ErrNotImplemented
}

func (s *Server) UpdateIndex(w http.ResponseWriter, r *http.Request) error {
	return errors.ErrNotImplemented
}

func (s *Server) DeleteIndex(w http.ResponseWriter, r *http.Request) error {
	return errors.ErrNotImplemented
}

// Returns a ULID from the path value, otherwise simply returns the path value string.
func parseIdentifier(value string) any {
	if id, err := ulid.Parse(value); err == nil {
		return id
	}
	return value
}
