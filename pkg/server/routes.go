package server

import (
	"net/http"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server/handler"
	"go.rtnl.ai/honu/pkg/server/middleware"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/server/response"
	"go.rtnl.ai/honu/pkg/store"
)

// Sets up the server's middleware and routes.
func (s *Server) setupRoutes() (err error) {
	// Kubernetes liveness probes.
	s.router.Handle("GET /healthz", handler.Func(s.Healthz))
	s.router.Handle("GET /livez", handler.Func(s.Healthz))
	s.router.Handle("GET /readyz", handler.Func(s.Readyz))

	// API Routes
	// Status/Heartbeat endpoint
	s.addPublic("GET /v1/status", s.Status)

	// Backups of the replica need the management token.
	s.addRoute("GET /v1/backup", s.Backup)

	// Databases resource. The system database is not listed and cannot be reached by
	// name, created, or dropped.
	s.addRoute("GET /v1/db", s.ListDatabases)
	s.addRoute("POST /v1/db", s.CreateDatabase)
	s.addRoute("GET /v1/db/{db}", s.RetrieveDatabase)
	s.addRoute("DELETE /v1/db/{db}", s.DropDatabase)

	// Peers resource, the replicas of the network, for an administrator.
	s.addRoute("GET /v1/peers", s.ListPeers)
	s.addRoute("POST /v1/peers", s.CreatePeer)
	s.addRoute("GET /v1/peers/{pid}", s.RetrievePeer)
	s.addRoute("PUT /v1/peers/{pid}", s.UpdatePeer)
	s.addRoute("DELETE /v1/peers/{pid}", s.DeletePeer)

	// Users resource, the accounts that can authenticate, for an administrator.
	s.addRoute("GET /v1/users", s.ListUsers)
	s.addRoute("POST /v1/users", s.CreateUser)
	s.addRoute("GET /v1/users/{user}", s.RetrieveUser)
	s.addRoute("DELETE /v1/users/{user}", s.DeleteUser)
	s.addRoute("PUT /v1/users/{user}/password", s.ChangePassword)

	// Authentication issues a token for a user. The management token of /v1/authenticate
	// is for the replica, and the database token of /v1/db/{db}/authenticate is for the
	// database named in the path.
	s.addPublic("POST /v1/authenticate", s.Authenticate)
	s.addPublic("POST /v1/db/{db}/authenticate", s.AuthenticateDatabase)

	// Every resource below belongs to the database named in the path; see database.
	// Collections resource
	s.addRoute("GET /v1/db/{db}/clct", s.ListCollections)
	s.addRoute("POST /v1/db/{db}/clct", s.CreateCollection)
	s.addRoute("GET /v1/db/{db}/clct/{clct}", s.RetrieveCollection)
	s.addRoute("PUT /v1/db/{db}/clct/{clct}", s.UpdateCollection)
	s.addRoute("DELETE /v1/db/{db}/clct/{clct}", s.DeleteCollection)

	// Objects resource. ServeMux routes HEAD requests to the GET pattern, so
	// RetrieveObject also serves HEAD.
	s.addRoute("GET /v1/db/{db}/clct/{clct}/count", s.CountObjects)
	s.addRoute("GET /v1/db/{db}/clct/{clct}/obj", s.ListObjects)
	s.addRoute("POST /v1/db/{db}/clct/{clct}/obj", s.CreateObject)
	s.addRoute("GET /v1/db/{db}/clct/{clct}/obj/{obj}", s.RetrieveObject)
	s.addRoute("PUT /v1/db/{db}/clct/{clct}/obj/{obj}", s.UpdateObject)
	s.addRoute("DELETE /v1/db/{db}/clct/{clct}/obj/{obj}", s.DeleteObject)
	s.addRoute("GET /v1/db/{db}/clct/{clct}/obj/{obj}/meta", s.ObjectMetadata)

	// Versions of an object. The version routes share the handlers of the latest
	// version, which read the version from the path.
	s.addRoute("GET /v1/db/{db}/clct/{clct}/obj/{obj}/ver", s.ObjectVersions)
	s.addRoute("POST /v1/db/{db}/clct/{clct}/obj/{obj}/ver", s.RestoreObject)
	s.addRoute("GET /v1/db/{db}/clct/{clct}/obj/{obj}/ver/{ver}", s.RetrieveObject)
	s.addRoute("GET /v1/db/{db}/clct/{clct}/obj/{obj}/ver/{ver}/meta", s.ObjectMetadata)

	// Indexes resource
	s.addRoute("GET /v1/db/{db}/clct/{clct}/idx", s.ListIndexes)
	s.addRoute("POST /v1/db/{db}/clct/{clct}/idx", s.CreateIndex)
	s.addRoute("GET /v1/db/{db}/clct/{clct}/idx/{idx}", s.RetrieveIndex)
	s.addRoute("PUT /v1/db/{db}/clct/{clct}/idx/{idx}", s.UpdateIndex)
	s.addRoute("DELETE /v1/db/{db}/clct/{clct}/idx/{idx}", s.DeleteIndex)

	// Reindexing rebuilds one index, or every index of the collection, for repair.
	s.addRoute("POST /v1/db/{db}/clct/{clct}/idx/reindex", s.Reindex)
	s.addRoute("POST /v1/db/{db}/clct/{clct}/idx/{idx}/reindex", s.Reindex)

	// Index queries stream the objects that match a value of the index.
	s.addRoute("GET /v1/db/{db}/clct/{clct}/idx/{idx}/obj", s.QueryIndex)

	return nil
}

// Returns the store of the database named by the db path value of the request, which
// is matched by its canonical form. ErrDatabaseNotFound is returned if the database
// does not exist, and for the system database, which is not served by these routes.
func (s *Server) database(r *http.Request) (*store.Store, error) {
	return s.dbs.Get(r.PathValue("db"))
}

// Registers the handler for the pattern, which includes the method, such as
// "GET /v1/db/{db}/clct/{clct}", wrapped in the middleware.
func (s *Server) addRoute(pattern string, h handler.Func, m ...middleware.Middleware) {
	s.router.Handle(pattern, middleware.Chain(h, append([]middleware.Middleware{s.authenticated}, m...)...))
}

// Registers the handler for the pattern without authentication, for the routes that
// need no token: the status of the replica and the routes that issue tokens.
func (s *Server) addPublic(pattern string, h handler.Func, m ...middleware.Middleware) {
	s.router.Handle(pattern, middleware.Chain(h, m...))
}

//===========================================================================
// Root Handler and Dispatching
//===========================================================================

// Returns the root handler of the server, which applies the top-level middleware to
// every request, whether or not it matches a route, and then dispatches it.
//
// response.Record is the outermost middleware, so that every middleware after it can
// read the status code, bytes written, duration, and route pattern of the request from
// the response.Recorder after calling next. dispatch records the route pattern, since
// r.Pattern is only set on the request that reaches the router.
//
// middleware.RequestID comes next, so that every reply, including redirects,
// maintenance replies, and unmatched routes, carries a request ID, and so that every
// middleware after it can read the request ID from the context. logger.AccessLog comes
// directly after it, so that every request, including those answered by later
// middleware, is logged once with its request ID. The metrics middleware (sc-42049)
// belongs next to it.
func (s *Server) rootHandler() http.Handler {
	return middleware.Chain(
		http.HandlerFunc(s.dispatch),
		response.Record,
		middleware.RequestID,
		logger.AccessLog,
		s.Maintenance(),
		middleware.RedirectTrailingSlash,
	)
}

// Serves a request that matches a route with the router. A request that matches no
// route receives a 404, and a request for a known path with the wrong method receives
// a 405 with the Allow header, both rendered in the negotiated content type.
//
// ServeMux has no hook for these replies, so the router's own handler for the request
// is run against a writer that captures its status and headers, and the reply is then
// rendered with render.Error. A catch-all route is not used, because it would also
// match the requests that should receive a 405.
func (s *Server) dispatch(w http.ResponseWriter, r *http.Request) {
	h, pattern := s.router.Handler(r)
	if pattern != "" {
		if rec := response.Find(w); rec != nil {
			rec.SetPattern(pattern)
		}

		// ServeHTTP is used rather than h, so that the router sets r.Pattern and the
		// path values for the handler.
		s.router.ServeHTTP(w, r)
		return
	}

	unmatched := &unmatchedWriter{header: make(http.Header)}
	h.ServeHTTP(unmatched, r)

	switch unmatched.code {
	case http.StatusNotFound:
		render.Error(w, r, errors.ErrRouteNotFound)
	case http.StatusMethodNotAllowed:
		w.Header().Set("Allow", unmatched.header.Get("Allow"))
		render.Error(w, r, errors.ErrMethodNotAllowed)
	default:
		// Not expected from ServeMux; let the router reply as it would by default.
		s.router.ServeHTTP(w, r)
	}
}

// Captures the status code and headers that the router writes for a request that
// matches no route, and discards the plain text body.
type unmatchedWriter struct {
	header http.Header
	code   int
}

func (u *unmatchedWriter) Header() http.Header {
	return u.header
}

func (u *unmatchedWriter) WriteHeader(code int) {
	if u.code == 0 {
		u.code = code
	}
}

func (u *unmatchedWriter) Write(b []byte) (int, error) {
	if u.code == 0 {
		u.code = http.StatusOK
	}
	return len(b), nil
}
