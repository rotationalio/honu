package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
)

// The maximum amount of time that a shutdown triggered by SIGINT or SIGTERM waits for
// in-flight requests to finish before the store is closed.
const shutdownTimeout = 35 * time.Second

// Create a new Honu database server/replica instance using the specified configuration.
// This function is the main entry point to initializing a honudb instance and should
// be called rather than constructing a server directly. This method ensures that the
// configuration is correctly loaded from the environment, that the logging defaults
// are set correctly, and that any observability tools are correctly configured.
func New(conf *config.Config) (s *Server, err error) {
	// Load the default configuration from the environment
	if conf == nil {
		if conf, err = config.New(); err != nil {
			return nil, err
		}
	}

	// Configure the global logger (level, console, and google cloud logging).
	logger.Configure(conf.Config)

	// Create the server and prepare to serve.
	s = &Server{
		conf: *conf,
		errc: make(chan error, 1),
		stop: make(chan struct{}),
	}

	// Load the TLS certificates before opening the store, so that a server with an
	// invalid certificate chain does not hold the lock on the database file.
	var tlsConfig *tls.Config
	if tlsConfig, err = newTLSConfig(conf.TLS); err != nil {
		return nil, err
	}

	// Open the databases in the data directory.
	if s.dbs, err = store.OpenDatabases(conf); err != nil {
		return nil, err
	}

	// The peers that the replica knows of before it has synced. The list is read before
	// the databases are opened, and written to the system database once they are.
	var bootstrap []*metadata.Peer
	if bootstrap, err = conf.LoadBootstrapPeers(); err != nil {
		// Invalid peers are left out of the list, which does not stop the server.
		var invalid errors.ValidationErrors
		if !errors.As(err, &invalid) {
			return nil, fmt.Errorf("could not load the peer bootstrap list: %w", err)
		}

		logger.Warn("skipped invalid peers of the bootstrap list",
			slog.String("path", conf.BootstrapPeers),
			slog.String("error", invalid.Error()),
		)
	}

	if err = s.dbs.System().BootstrapPeers(bootstrap); err != nil {
		s.dbs.Close()
		return nil, fmt.Errorf("could not store the peer bootstrap list: %w", err)
	}

	// Create the router and register the routes
	s.router = http.NewServeMux()
	if err = s.setupRoutes(); err != nil {
		s.dbs.Close()
		return nil, err
	}

	// Create the http server
	s.srv = &http.Server{
		Addr:              s.conf.BindAddr,
		Handler:           s.rootHandler(),
		TLSConfig:         tlsConfig,
		Protocols:         newProtocols(),
		ErrorLog:          nil,
		ReadHeaderTimeout: s.conf.ReadTimeout,
		WriteTimeout:      s.conf.WriteTimeout,
		IdleTimeout:       s.conf.IdleTimeout,
	}

	return s, nil
}

// A Honu Database server implements several services as enabled for interaction with
// the Honu replica network including:
//
// 1. A database api client for users to interact with the database
// 2. An administrative client for managing peers and the replica
// 3. A replication service with auto-adapting anti-entropy replication
// 4. A metrics server for prometheus to scrape data
//
// The server may also implement background services as required.
type Server struct {
	sync.RWMutex
	dbs         *store.Databases
	conf        config.Config
	srv         *http.Server
	router      *http.ServeMux
	url         *url.URL
	started     time.Time
	errc        chan error    // receives the error that Serve returns
	stop        chan struct{} // closed by Shutdown to stop the signal handler
	shutdown    sync.Once     // ensures the server and store are only shut down once
	shutdownErr error         // the result of the first call to Shutdown
	healthy     bool
	ready       bool
}

// Serve the Honu database until the server is shut down, either by a call to Shutdown
// or by the process receiving SIGINT or SIGTERM. Serve returns nil if the server shut
// down cleanly, otherwise it returns the error that stopped the server.
func (s *Server) Serve() (err error) {
	// Create a socket to listen on and infer the final URL.
	// NOTE: if the bindaddr is 127.0.0.1:0 for testing, a random port will be assigned,
	// manually creating the listener will allow us to determine which port.
	// When we start listening all incoming requests will be buffered until the server
	// actually starts up in its own go routine below.
	var sock net.Listener
	if sock, err = net.Listen("tcp", s.srv.Addr); err != nil {
		return fmt.Errorf("could not listen on bind addr %s: %s", s.srv.Addr, err)
	}

	// Shut down gracefully when the process is interrupted or terminated. The handler
	// is registered before the server reports that it is ready, so that a signal sent
	// to a ready server is never handled by the default action of exiting the process.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	go s.handleSignals(signals)

	// Record the local replica as a peer before it is ready, now that the port is known. A
	// shutdown that has already closed the databases is not a failure to register.
	if err = s.register(sock.Addr()); err != nil && !errors.Is(err, errors.ErrClosed) {
		sock.Close()
		return fmt.Errorf("could not register the local replica as a peer: %w", err)
	}

	s.setURL(sock.Addr())
	s.SetStatus(true, true)
	s.started = time.Now()

	// Listen for HTTP requests and handle them.
	go func() {
		// Make sure we don't use the external err to avoid data races.
		if serr := s.serve(sock); !errors.Is(serr, http.ErrServerClosed) {
			s.errc <- serr
		}
	}()

	logger.Info("honu database server started",
		slog.String("url", s.URL()),
		slog.Bool("tls", s.conf.TLS.Enabled()),
		slog.Bool("verify_clients", s.conf.TLS.VerifyClients),
	)
	return <-s.errc
}

// ServeTLS if a tls configuration is provided, otherwise Serve.
func (s *Server) serve(sock net.Listener) error {
	if s.srv.TLSConfig != nil {
		return s.srv.ServeTLS(sock, "", "")
	}
	return s.srv.Serve(sock)
}

// Waits for SIGINT or SIGTERM and then shuts down the server, or returns without doing
// anything if the server is shut down by a direct call to Shutdown.
func (s *Server) handleSignals(signals <-chan os.Signal) {
	select {
	case sig := <-signals:
		logger.Info("received signal, shutting down", slog.String("signal", sig.String()))
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		// Serve returns the result of the shutdown, so it is not handled here.
		s.Shutdown(ctx)
	case <-s.stop:
	}
}

// Shutdown gracefully stops the server: it reports that the server is unhealthy, stops
// accepting new requests, and waits for in-flight requests to finish or for ctx to be
// done. A running backup is canceled first, so that it does not hold up the shutdown.
// It then closes the store, after the HTTP server so that no request can use a
// closed store. Serve returns when the shutdown is complete.
//
// Shutdown returns the errors from stopping the HTTP server and closing the store, and
// Serve returns the same result. Only the first call shuts the server down; later calls
// return the result of the first call.
func (s *Server) Shutdown(ctx context.Context) error {
	s.shutdown.Do(func() {
		logger.Info("gracefully shutting down honu database server")
		close(s.stop)
		s.SetStatus(false, false)
		s.srv.SetKeepAlivesEnabled(false)

		s.dbs.CancelBackups()

		var errs []error
		if err := s.srv.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("could not shut down http server: %w", err))
		}

		if err := s.dbs.Close(); err != nil {
			errs = append(errs, fmt.Errorf("could not close databases: %w", err))
		}
		s.shutdownErr = errors.Join(errs...)

		// Unblock Serve. The send never blocks: if errc already holds an error then
		// Serve returns that error, which stopped the server before the shutdown.
		select {
		case s.errc <- s.shutdownErr:
		default:
		}
	})
	return s.shutdownErr
}

// SetStatus sets the health and ready status on the server, modifying the behavior of
// the kubernetes probe responses.
func (s *Server) SetStatus(health, ready bool) {
	s.Lock()
	s.healthy = health
	s.ready = ready
	s.Unlock()
	logger.Debug("server status set", slog.Bool("health", health), slog.Bool("ready", ready))
}

// URL returns the endpoint of the server as determined by the configuration and the
// socket address and port (if specified). Returns an empty string if the server has not
// started serving yet.
func (s *Server) URL() string {
	s.RLock()
	defer s.RUnlock()
	if s.url == nil {
		return ""
	}
	return s.url.String()
}

func (s *Server) setURL(addr net.Addr) {
	s.Lock()
	defer s.Unlock()

	s.url = &url.URL{
		Scheme: "http",
		Host:   addr.String(),
	}

	if s.srv.TLSConfig != nil {
		s.url.Scheme = "https"
	}

	if tcp, ok := addr.(*net.TCPAddr); ok && tcp.IP.IsUnspecified() {
		s.url.Host = fmt.Sprintf("127.0.0.1:%d", tcp.Port)
	}
}
