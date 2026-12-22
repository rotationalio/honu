// Package honutest runs a Honu server for tests, so that a test (in this module or in
// a package that uses the Honu client) can make requests to a real database: the
// server listens on a random local port, stores its data in a temporary directory,
// and is shut down when the test ends.
//
//	srv := honutest.New(t)
//	cli := srv.Client(t)
//
// The server holds a database named Database, which the DSN of the server names, so
// that a client of the server reads and writes its collections there.
//
// The server serves cleartext HTTP/1.1 and HTTP/2 by default, or TLS with a
// certificate issued by a test certificate authority (see WithTLS and WithMutualTLS),
// in which case Client returns a client that trusts that authority.
package honutest

import (
	"context"
	"net/url"
	"testing"
	"time"

	_ "go.rtnl.ai/honu/pkg/auth/password/passwordtest"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/server"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/x/region"
)

const (
	// PID is the process ID of a test server, which writes its versions in the
	// DEVELOPMENT region unless WithConfig changes them.
	PID = 8

	// Database is the name of the database that a test server is created with and that
	// its DSN names.
	Database = "honutest"

	// AdminUsername and AdminPassword are the credentials of the admin user that every
	// test server creates. The DSN of the server has them, so its clients authenticate.
	AdminUsername = "admin"
	AdminPassword = "theeaglefliesatmidnight"

	// ShutdownTimeout is how long a test server waits for requests to finish when it
	// is shut down at the end of a test.
	ShutdownTimeout = 5 * time.Second

	// The read, write, and idle timeouts of a test server and how long it may take to
	// start.
	timeout = 5 * time.Second
)

// Server is a Honu server that is serving on a random local port. Its URL (the http
// or https URL of the server) and DSN (to connect a client to it) are set once it has
// started.
type Server struct {
	*server.Server
	Config config.Config
	DSN    string

	// The test certificate authority that issued the server's certificate and the
	// chain of the certificate (written to Config.TLS.ChainPath), or nil if the server
	// does not serve TLS. The chain is valid for client authentication as well, so a
	// client may present it to a server that verifies clients.
	CA    *certstest.CA
	Chain *certstest.Chain

	mode client.TLSMode
}

// Option configures a test server.
type Option func(*options)

type options struct {
	tls     bool
	mutual  bool
	configs []func(*config.Config)
}

// WithTLS serves TLS with a certificate issued by a new test certificate authority for
// 127.0.0.1 and localhost. The DSN of the server verifies the certificate.
func WithTLS() Option {
	return func(o *options) {
		o.tls = true
	}
}

// WithMutualTLS is like WithTLS, but the server also requires clients to present a
// certificate issued by the test certificate authority. The DSN of the server uses
// mutual TLS and Client presents the server's own certificate.
func WithMutualTLS() Option {
	return func(o *options) {
		o.tls = true
		o.mutual = true
	}
}

// WithConfig changes the configuration of the server before it is created, after the
// defaults and the TLS configuration are set; for example, to set a document size
// limit or to start the server in maintenance mode. The bind address and data path
// should not be changed, since they make the server safe to run in parallel tests.
func WithConfig(fn func(*config.Config)) Option {
	return func(o *options) {
		o.configs = append(o.configs, fn)
	}
}

// New starts a Honu server and returns it once it is serving. The test fails if the
// server cannot be created or started, and the server is shut down when the test (and
// any cleanup registered after New, such as closing clients) has finished.
func New(t testing.TB, opts ...Option) *Server {
	t.Helper()

	o := &options{}
	for _, opt := range opts {
		opt(o)
	}

	s := &Server{
		Config: config.Config{
			Config:       logger.Config{LogLevel: logger.LevelDecoder(logger.LevelError)},
			PID:          PID,
			Region:       region.DEVELOPMENT,
			BindAddr:     "127.0.0.1:0",
			ReadTimeout:  timeout,
			WriteTimeout: timeout,
			IdleTimeout:  timeout,
			Store:        config.StoreConfig{DataDir: t.TempDir()},
		},
		mode: client.TLSDisable,
	}

	// The admin user is bootstrapped when the server opens its databases.
	s.Config.Auth = config.AuthConfig{AdminUsername: AdminUsername, AdminPassword: AdminPassword}

	if o.tls {
		s.CA = certstest.NewCA(t, 1)
		s.Chain = s.CA.Issue(t)
		s.Config.TLS = config.TLSConfig{ChainPath: s.Chain.WriteFile(t), VerifyClients: o.mutual}
		s.mode = client.TLSVerify
		if o.mutual {
			s.mode = client.TLSMutual
		}
	}

	for _, fn := range o.configs {
		fn(&s.Config)
	}

	// The database is created before the server opens the data directory, since the
	// registry holds its files open. A read-only server can open it but not create it.
	createDatabase(t, s.Config)

	var err error
	if s.Server, err = server.New(&s.Config); err != nil {
		t.Fatalf("could not create the honu server: %s", err)
	}

	served := make(chan error, 1)
	go func() { served <- s.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
		defer cancel()
		// A connection that a client opened but never used delays the shutdown until
		// its deadline (see golang/go#22682), which is not an error of the test.
		if err := s.Shutdown(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("could not shut down the honu server: %s", err)
		}
		<-served
	})

	// The server listens before it sets its URL, so it accepts requests once its URL
	// is set; Serve only returns early if the server could not listen.
	deadline := time.Now().Add(timeout)
	for s.URL() == "" {
		select {
		case err := <-served:
			served <- err
			t.Fatalf("the honu server stopped before it started serving: %v", err)
		case <-time.After(5 * time.Millisecond):
		}

		if time.Now().After(deadline) {
			t.Fatalf("the honu server did not start serving within %s", timeout)
		}
	}

	u, err := url.Parse(s.URL())
	if err != nil {
		t.Fatalf("could not parse the url of the honu server: %s", err)
	}
	credentials := url.UserPassword(AdminUsername, AdminPassword).String()
	s.DSN = "honu://" + credentials + "@" + u.Host + "/" + Database + "?tlsmode=" + string(s.mode)
	return s
}

// Client returns a client of the server, which trusts the server's certificate
// authority and, if the server verifies clients, presents the server's certificate.
// The options are applied after these, so they can change them. The test fails if the
// client cannot be created.
func (s *Server) Client(t testing.TB, opts ...client.ClientOption) client.Client {
	t.Helper()
	return s.newClient(t, s.DSN, opts...)
}

// DatabaseClient returns a client of the server like Client, whose DSN names the
// database instead of the test database, or names no database if it is empty.
func (s *Server) DatabaseClient(t testing.TB, database string, opts ...client.ClientOption) client.Client {
	t.Helper()
	u, err := url.Parse(s.DSN)
	if err != nil {
		t.Fatalf("could not parse the DSN of the honu server: %s", err)
	}
	u.Path = "/" + database
	return s.newClient(t, u.String(), opts...)
}

// Returns a client of the server with the DSN; see Client.
func (s *Server) newClient(t testing.TB, dsn string, opts ...client.ClientOption) client.Client {
	t.Helper()

	var defaults []client.ClientOption
	if s.Chain != nil {
		defaults = append(defaults, client.WithRootCAs(s.Chain.RootPool()))
		if s.mode == client.TLSMutual {
			defaults = append(defaults, client.WithClientCertificate(s.Chain.TLSCertificate()))
		}
	}

	cli, err := client.New(dsn, append(defaults, opts...)...)
	if err != nil {
		t.Fatalf("could not create a client of the honu server: %s", err)
	}
	return cli
}

// Creates the test database in the data directory of the configuration. The registry
// needs only the identity and the data directory of the server, so the server's other
// settings, such as TLS, are left for the server to report.
func createDatabase(t testing.TB, conf config.Config) {
	t.Helper()
	conf.Store.ReadOnly = false
	conf.TLS = config.TLSConfig{}

	dbs, err := store.OpenDatabases(&conf)
	if err != nil {
		t.Fatalf("could not open the databases of the honu server: %s", err)
	}

	if err = dbs.Create(&metadata.Database{Name: Database}); err != nil {
		dbs.Close()
		t.Fatalf("could not create the %s database: %s", Database, err)
	}

	if err = dbs.Close(); err != nil {
		t.Fatalf("could not close the databases of the honu server: %s", err)
	}
}
