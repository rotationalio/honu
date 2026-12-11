package server

import (
	"net/http"
	"time"

	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server/middleware"
	"go.rtnl.ai/honu/pkg/server/render"
)

// If the server is in maintenance mode, aborts the current request and renders the
// maintenance mode status instead. Returns nil if not in maintenance mode.
//
// The kubernetes probes are passed to the next handler, so that a server in
// maintenance mode still reports that it is healthy and is not restarted.
func (s *Server) Maintenance() middleware.Middleware {
	if s.conf.Maintenance {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/healthz", "/livez", "/readyz":
					next.ServeHTTP(w, r)
					return
				}

				// Instead of logging at the error level (503) just warn that clients
				// aren't able to access the database because of maintenance mode.
				logger.SetAccessLevel(r.Context(), logger.LevelWarn)

				render.Negotiate(r).Render(http.StatusServiceUnavailable, w, &api.StatusReply{
					Status:  serverStatusMaintenance,
					Version: pkg.Version(false),
					Uptime:  time.Since(s.started).String(),
				})
			})
		}
	}
	return nil
}
