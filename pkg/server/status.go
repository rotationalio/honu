package server

import (
	"net/http"
	"time"

	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server/render"
)

const (
	serverStatusOK          = "ok"
	serverStatusNotReady    = "not ready"
	serverStatusUnhealthy   = "unhealthy"
	serverStatusMaintenance = "maintenance"
)

// Status reports the version and uptime of the server
func (s *Server) Status(w http.ResponseWriter, r *http.Request) error {
	// Status is a heartbeat that clients and peers request often.
	logger.SetAccessLevel(r.Context(), logger.LevelDebug)

	var state string
	s.RLock()
	switch {
	case s.healthy && s.ready:
		state = serverStatusOK
	case s.healthy && !s.ready:
		state = serverStatusNotReady
	case !s.healthy:
		state = serverStatusUnhealthy
	}
	s.RUnlock()

	return render.Negotiate(r).Render(http.StatusOK, w, &api.StatusReply{
		Status:  state,
		Version: pkg.Version(false),
		Uptime:  time.Since(s.started).String(),
	})
}

// Healthz is used to alert k8s to the health/liveness status of the server.
func (s *Server) Healthz(w http.ResponseWriter, r *http.Request) error {
	// Kubernetes probes every few seconds, which would fill the logs.
	logger.SetAccessLevel(r.Context(), logger.LevelTrace)

	s.RLock()
	defer s.RUnlock()

	if !s.healthy {
		return render.Text(http.StatusServiceUnavailable, w, serverStatusUnhealthy)
	}
	return render.Text(http.StatusOK, w, serverStatusOK)
}

// Readyz is used to alert k8s to the readiness status of the server.
func (s *Server) Readyz(w http.ResponseWriter, r *http.Request) error {
	// Kubernetes probes every few seconds, which would fill the logs.
	logger.SetAccessLevel(r.Context(), logger.LevelTrace)

	s.RLock()
	defer s.RUnlock()

	if !s.ready {
		return render.Text(http.StatusServiceUnavailable, w, serverStatusNotReady)
	}
	return render.Text(http.StatusOK, w, serverStatusOK)
}
