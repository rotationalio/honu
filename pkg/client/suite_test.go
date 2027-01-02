package client_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/mime"
)

// The client is tested against a Honu server in each of its TLS modes. A suite starts
// one server for all of its tests, and drops every collection after each test and
// subtest, so that each starts with an empty database. The suites of the modes have
// their own servers, so they run in parallel.
func TestClient(t *testing.T) {
	modes := []struct {
		name string
		opts []honutest.Option
	}{
		{"Cleartext", nil},
		{"TLS", []honutest.Option{honutest.WithTLS()}},
		{"MutualTLS", []honutest.Option{honutest.WithMutualTLS()}},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			suite.Run(t, &clientSuite{opts: mode.opts})
		})
	}
}

// clientSuite runs the client's tests against a Honu server.
type clientSuite struct {
	suite.Suite
	opts  []honutest.Option // the options of the server, such as its TLS mode
	srv   *honutest.Server
	admin client.Client // drops the collections that a test created
}

// The formats that the client can send and receive values in (see WithFormat).
var formats = []mime.MIME{mime.HONU, mime.MSGPACK, mime.JSON}

// Starts the server, which is shut down when the suite ends.
func (s *clientSuite) SetupSuite() {
	s.srv = honutest.New(s.T(), s.opts...)
	s.admin = s.srv.Client(s.T())
}

// Resets the server after each test (see reset).
func (s *clientSuite) TearDownTest() {
	s.reset()
}

// Resets the server after each subtest (see reset).
func (s *clientSuite) TearDownSubTest() {
	s.reset()
}

// Drops every database other than the test database, every collection in the test
// database, with its objects and indexes, and every peer other than the server.
func (s *clientSuite) reset() {
	require := s.Require()
	ctx := s.T().Context()

	databases, err := s.admin.ListDatabases(ctx)
	require.NoError(err, "could not list the databases to drop them after the test")

	for _, db := range databases {
		if db.Name != honutest.Database {
			require.NoError(s.admin.DropDatabase(ctx, db.Name), "could not drop database %q after the test", db.Name)
		}
	}

	peers, err := s.admin.ListPeers(ctx)
	require.NoError(err, "could not list the peers to delete them after the test")

	for _, peer := range peers {
		if peer.PID != honutest.PID {
			require.NoError(s.admin.DeletePeer(ctx, peer.PID), "could not delete peer %d after the test", peer.PID)
		}
	}

	collections, err := s.admin.ListCollections(ctx)
	require.NoError(err, "could not list the collections to drop them after the test")

	for _, c := range collections {
		require.NoError(s.admin.DeleteCollection(ctx, c.ID.String()), "could not drop collection %q after the test", c.Name)
	}
}

// Returns a client of the server for the current test.
func (s *clientSuite) client(opts ...client.ClientOption) client.Client {
	return s.srv.Client(s.T(), opts...)
}

// Runs the test as a subtest for each format, with a client that uses the format; the
// database is reset after each subtest.
func (s *clientSuite) eachFormat(test func(cli client.Client)) {
	for _, format := range formats {
		s.Run(format.String(), func() {
			test(s.client(client.WithFormat(format)))
		})
	}
}

// Requires that the error is the reply of the status error.
func requireStatusError(t *testing.T, err error, expected *errors.StatusError) {
	t.Helper()
	serr := &errors.StatusError{}
	require.True(t, errors.As(err, &serr), "expected %v to be a status error", err)
	require.Equal(t, expected.Code, serr.Code, "expected the status code of %v", expected)
	require.Equal(t, expected.Message, serr.Message, "expected the error message of %v", expected)
}
