package server

import (
	"net/http"

	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
)

// ListDatabases writes the metadata of every database on the replica, except the
// system database: a JSON array, or a stream of lani frames.
func (s *Server) ListDatabases(w http.ResponseWriter, r *http.Request) (err error) {
	var databases []*metadata.Database
	if databases, err = s.dbs.List(); err != nil {
		return err
	}

	// An empty list is rendered as an empty JSON array rather than null.
	if databases == nil {
		databases = make([]*metadata.Database, 0)
	}
	return render.Negotiate(r).Render(http.StatusOK, w, render.Frames[*metadata.Database](databases))
}

// CreateDatabase creates the database in the request body, with no collections. The
// replica sets the ID, version, and timestamps, so the body must not set an ID. The
// reply is 201 with the database and its ETag, 409 if the name is in use, and 400 if
// the name is invalid or reserved.
func (s *Server) CreateDatabase(w http.ResponseWriter, r *http.Request) (err error) {
	db := &metadata.Database{}
	if err = mime.Bind(w, r, db); err != nil {
		return err
	}

	if err = s.dbs.Create(db); err != nil {
		return err
	}

	setDatabaseHeaders(w.Header(), db)
	return render.Negotiate(r).Render(http.StatusCreated, w, db)
}

// RetrieveDatabase writes the metadata of the database named in the path, matched by
// its canonical name, with its ETag. The reply is 404 if the database does not exist,
// has been dropped, or is the system database, and 304 with no body if If-None-Match
// matches its ETag.
func (s *Server) RetrieveDatabase(w http.ResponseWriter, r *http.Request) (err error) {
	var db *metadata.Database
	if db, err = s.dbs.Retrieve(r.PathValue("db")); err != nil {
		return err
	}

	setDatabaseHeaders(w.Header(), db)
	if notModified(w, r) {
		return nil
	}
	return render.Negotiate(r).Render(http.StatusOK, w, db)
}

// DropDatabase drops the database named in the path and all of its collections. The
// reply is 204 with no body, or 404 if the database does not exist, has been dropped,
// or is the system database.
func (s *Server) DropDatabase(w http.ResponseWriter, r *http.Request) (err error) {
	if err = s.dbs.Drop(r.PathValue("db")); err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Sets the ETag of the database, the version of its metadata.
func setDatabaseHeaders(header http.Header, db *metadata.Database) {
	if db.Version != nil {
		header.Set(headerETag, db.Version.Scalar.ETag())
	}
}
