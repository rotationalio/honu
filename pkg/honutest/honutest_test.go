package honutest_test

import (
	"fmt"
	"net"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/metadata"
)

// A test server is served in each TLS mode and its client connects to it, while a
// client without the certificates that the mode needs is refused.
func TestNew(t *testing.T) {
	tests := []struct {
		name   string
		opts   []honutest.Option
		scheme string
		mode   client.TLSMode
		refuse []client.ClientOption // a client with these options cannot connect
	}{
		{
			name:   "Cleartext",
			scheme: "http",
			mode:   client.TLSDisable,
		},
		{
			name:   "TLS",
			opts:   []honutest.Option{honutest.WithTLS()},
			scheme: "https",
			mode:   client.TLSVerify,
			refuse: []client.ClientOption{client.WithRootCAs(certstest.NewCA(t, 0).Issue(t).RootPool())},
		},
		{
			name:   "MutualTLS",
			opts:   []honutest.Option{honutest.WithMutualTLS()},
			scheme: "https",
			mode:   client.TLSMutual,
			refuse: []client.ClientOption{client.WithClientCertificate(certstest.NewCA(t, 0).Issue(t).TLSCertificate())},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := honutest.New(t, tc.opts...)

			u, err := url.Parse(srv.URL())
			require.NoError(t, err, "could not parse the url of the server")
			require.Equal(t, tc.scheme, u.Scheme, "expected the scheme of the server's url")
			require.Equal(t, "127.0.0.1", u.Hostname(), "expected the server to listen on the loopback address")
			require.NotEqual(t, "0", u.Port(), "expected the server to listen on a random port")
			require.Equal(t, "honu://"+url.UserPassword(honutest.AdminUsername, honutest.AdminPassword).String()+"@"+u.Host+"/"+honutest.Database+"?tlsmode="+string(tc.mode), srv.DSN, "expected the DSN of the server to name the test database and the admin credentials")
			require.Equal(t, tc.scheme == "https", srv.CA != nil && srv.Chain != nil, "expected a test CA only if the server serves TLS")

			cli := srv.Client(t)
			status, err := cli.Status(t.Context())
			require.NoError(t, err, "expected the client to connect to the server")
			require.Equal(t, "ok", status.Status, "expected the server to be serving")

			_, err = cli.CreateCollection(t.Context(), &metadata.Collection{Name: "ducks"})
			require.NoError(t, err, "expected the server to store a collection")

			if tc.refuse != nil {
				_, err = srv.Client(t, tc.refuse...).Status(t.Context())
				require.Error(t, err, "expected a client without the certificates of the server's CA to be refused")
			}
		})
	}
}

// The configuration of the server can be changed before the server is created.
func TestWithConfig(t *testing.T) {
	srv := honutest.New(t,
		honutest.WithConfig(func(c *config.Config) { c.Maintenance = true }),
		honutest.WithConfig(func(c *config.Config) { c.PID = 42 }),
	)
	require.Equal(t, uint32(42), srv.Config.PID, "expected every configuration function to be applied")

	status, err := srv.Client(t).Status(t.Context())
	require.NoError(t, err, "expected the client to connect to the server")
	require.Equal(t, "maintenance", status.Status, "expected the server to start in maintenance mode")
}

// Each test server has its own port and store, and is shut down when its test ends.
func TestShutdown(t *testing.T) {
	var addrs []string
	for i := range 2 {
		t.Run("Server", func(t *testing.T) {
			srv := honutest.New(t)
			cli := srv.Client(t)
			_, err := cli.CreateCollection(t.Context(), &metadata.Collection{Name: "ducks"})
			require.NoError(t, err, "expected each server to have its own store (server %d)", i)

			u, err := url.Parse(srv.URL())
			require.NoError(t, err, "could not parse the url of the server")
			addrs = append(addrs, u.Host)
		})
	}

	require.Len(t, addrs, 2, "expected both servers to start")
	require.NotEqual(t, addrs[0], addrs[1], "expected each server to listen on its own port")

	for _, addr := range addrs {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
		}
		require.Error(t, err, "expected the server at %s to be shut down when its test ended", addr)
	}
}

// A test fails, rather than hanging, if its server cannot start.
func TestNewFails(t *testing.T) {
	tests := []struct {
		name  string
		opts  []honutest.Option
		fatal string // the start of the failure message
	}{
		{
			name:  "InvalidConfig",
			opts:  []honutest.Option{honutest.WithConfig(func(c *config.Config) { c.TLS.ChainPath = "/does/not/exist.pem" })},
			fatal: "could not create the honu server",
		},
		{
			name:  "CannotListen",
			opts:  []honutest.Option{honutest.WithConfig(func(c *config.Config) { c.BindAddr = "256.0.0.1:0" })},
			fatal: "the honu server stopped before it started serving",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ft := &fatalT{TB: t}
			done := make(chan struct{})

			// Fatalf stops the goroutine that calls it, as it does for a test.
			go func() {
				defer close(done)
				honutest.New(ft, tc.opts...)
			}()

			select {
			case <-done:
			case <-time.After(10 * time.Second):
				require.Fail(t, "expected New to fail rather than hang")
			}
			require.True(t, strings.HasPrefix(ft.fatal, tc.fatal), "expected the test to fail with the reason the server did not start, got %q", ft.fatal)
		})
	}
}

// Records the failure of a test without failing the test that runs it, so that a
// failure of New can be tested.
type fatalT struct {
	testing.TB
	fatal string
}

func (t *fatalT) Fatalf(format string, args ...any) {
	t.fatal = fmt.Sprintf(format, args...)
	runtime.Goexit()
}
