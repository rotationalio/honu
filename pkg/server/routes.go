package server

import (
	"go.rtnl.ai/honu/pkg/server/handler"
	"go.rtnl.ai/honu/pkg/server/middleware"
)

// Sets up the server's middleware and routes.
func (s *Server) setupRoutes() (err error) {
	middleware := []middleware.Middleware{
		s.Maintenance(),
	}

	// Kubernetes liveness probes added before middleware.
	s.router.Handle("GET /healthz", handler.Func(s.Healthz))
	s.router.Handle("GET /livez", handler.Func(s.Healthz))
	s.router.Handle("GET /readyz", handler.Func(s.Readyz))

	// API Routes
	// Status/Heartbeat endpoint
	s.addRoute("GET /v1/status", s.Status, middleware...)

	// Collections resource
	s.addRoute("GET /v1/collections", s.ListCollections, middleware...)
	s.addRoute("POST /v1/collections", s.CreateCollection, middleware...)
	s.addRoute("GET /v1/collections/{collectionID}", s.RetrieveCollection, middleware...)
	s.addRoute("PUT /v1/collections/{collectionID}", s.UpdateCollection, middleware...)
	s.addRoute("DELETE /v1/collections/{collectionID}", s.DeleteCollection, middleware...)

	// Indexes resource
	s.addRoute("GET /v1/collections/{collectionID}/indexes", s.ListIndexes, middleware...)
	s.addRoute("POST /v1/collections/{collectionID}/indexes", s.CreateIndex, middleware...)
	s.addRoute("GET /v1/collections/{collectionID}/indexes/{indexID}", s.RetrieveIndex, middleware...)
	s.addRoute("PUT /v1/collections/{collectionID}/indexes/{indexID}", s.UpdateIndex, middleware...)
	s.addRoute("DELETE /v1/collections/{collectionID}/indexes/{indexID}", s.DeleteIndex, middleware...)

	return nil
}

// Registers the handler for the pattern, which includes the method, such as
// "GET /v1/collections/{collectionID}", wrapped in the middleware.
func (s *Server) addRoute(pattern string, h handler.Func, m ...middleware.Middleware) {
	s.router.Handle(pattern, middleware.Chain(h, m...))
}
