package client_test

import (
	"net/http"

	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
)

// Returns the names of the databases.
func databaseNames(databases []*metadata.Database) []string {
	names := make([]string, 0, len(databases))
	for _, db := range databases {
		names = append(names, db.Name)
	}
	return names
}

// A database is created, listed, retrieved, and dropped by its name in any case, and
// the system database cannot be reached.
func (s *clientSuite) TestDatabases() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		list, err := cli.ListDatabases(ctx)
		require.NoError(err, "could not list the databases")
		require.Equal([]string{honutest.Database}, databaseNames(list), "expected only the test database, without the system database")

		lagoon, err := cli.CreateDatabase(ctx, &metadata.Database{Name: "Lagoon", Flags: 1})
		require.NoError(err, "could not create the lagoon database")
		require.Equal("lagoon", lagoon.Name, "expected the database to be stored with its canonical name")
		require.False(lagoon.ID.IsZero(), "expected the server to assign the database ID")
		require.Equal(uint8(1), lagoon.Flags, "expected the flags of the created database")
		require.NotNil(lagoon.Version, "expected the created database to have a version")
		require.Equal(uint32(honutest.PID), lagoon.Version.Scalar.PID, "expected the version to be stamped with the PID of the server")

		retrieved, err := cli.RetrieveDatabase(ctx, "LAGOON")
		require.NoError(err, "could not retrieve the database by its name in another case")
		require.Equal(lagoon.ID, retrieved.ID, "expected the created database to be retrieved")

		list, err = cli.ListDatabases(ctx)
		require.NoError(err, "could not list the databases")
		require.ElementsMatch([]string{honutest.Database, "lagoon"}, databaseNames(list), "expected the created database to be listed")

		_, err = cli.CreateDatabase(ctx, &metadata.Database{Name: "LAGOON"})
		requireStatusError(s.T(), err, errors.ErrDatabaseExists)

		for _, name := range []string{"honu", "HONU", "two words"} {
			_, err = cli.CreateDatabase(ctx, &metadata.Database{Name: name})
			serr := &errors.StatusError{}
			require.True(errors.As(err, &serr), "expected creating %q to fail with a status error", name)
			require.Equal(http.StatusBadRequest, serr.Code, "expected %q to be rejected as an invalid name", name)
		}

		_, err = cli.RetrieveDatabase(ctx, "honu")
		requireStatusError(s.T(), err, errors.ErrDatabaseNotFound)
		requireStatusError(s.T(), cli.DropDatabase(ctx, "honu"), errors.ErrDatabaseNotFound)

		require.NoError(cli.DropDatabase(ctx, "Lagoon"), "could not drop the database by its name in another case")

		_, err = cli.RetrieveDatabase(ctx, "lagoon")
		requireStatusError(s.T(), err, errors.ErrDatabaseNotFound)
		requireStatusError(s.T(), cli.DropDatabase(ctx, "lagoon"), errors.ErrDatabaseNotFound)
	})
}

// A client whose DSN names a database reads and writes the collections of that
// database, and can still manage the other databases. A client whose DSN names no
// database can manage databases but cannot reach collections.
func (s *clientSuite) TestDatabaseClients() {
	require := s.Require()
	ctx := s.T().Context()

	// The test database's client creates the lagoon database and a collection in each.
	cli := s.client()
	_, err := cli.CreateDatabase(ctx, &metadata.Database{Name: "lagoon"})
	require.NoError(err, "could not create the lagoon database")
	s.createCollection(cli, "ducks")

	lagoon := s.srv.DatabaseClient(s.T(), "LAGOON")
	s.createCollection(lagoon, "ducks")
	s.createCollection(lagoon, "geese")

	collections, err := lagoon.ListCollections(ctx)
	require.NoError(err, "could not list the collections of the lagoon database")
	require.Len(collections, 2, "expected the collections of the lagoon database")

	collections, err = cli.ListCollections(ctx)
	require.NoError(err, "could not list the collections of the test database")
	require.Len(collections, 1, "expected only the collections of the test database")

	// A client without a database manages databases, but has no collections.
	admin := s.srv.DatabaseClient(s.T(), "")
	list, err := admin.ListDatabases(ctx)
	require.NoError(err, "expected a client without a database to list databases")
	require.ElementsMatch([]string{honutest.Database, "lagoon"}, databaseNames(list), "expected every database to be listed")

	_, err = admin.ListCollections(ctx)
	require.ErrorIs(err, client.ErrNoDatabase, "expected a client without a database to have no collections")

	// The lagoon client can drop another database, and then its own.
	_, err = lagoon.CreateDatabase(ctx, &metadata.Database{Name: "kelp"})
	require.NoError(err, "expected the lagoon client to create another database")
	require.NoError(lagoon.DropDatabase(ctx, "kelp"), "expected the lagoon client to drop another database")
	require.NoError(admin.DropDatabase(ctx, "lagoon"), "could not drop the lagoon database")

	_, err = lagoon.ListCollections(ctx)
	requireStatusError(s.T(), err, errors.ErrDatabaseNotFound)

	collections, err = cli.ListCollections(ctx)
	require.NoError(err, "could not list the collections of the test database")
	require.Len(collections, 1, "expected dropping lagoon to leave the test database's collections")
}

// RetrieveDatabase with IfNoneMatch returns ErrNotModified and no database when an entity
// tag matches the ETag of the database, and the database when none of them do. A missing
// database is still an error.
func (s *clientSuite) TestRetrieveDatabaseIfNoneMatch() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		lagoon, err := cli.CreateDatabase(ctx, &metadata.Database{Name: "lagoon"})
		require.NoError(err, "could not create the lagoon database")
		version := lagoon.Version.Scalar

		for _, option := range []client.RequestOption{
			client.IfNoneMatch(version),
			client.IfNoneMatch(&version),
			client.IfNoneMatch("0.0", version.String()),
			client.IfNoneMatch("*"),
		} {
			db, err := cli.RetrieveDatabase(ctx, "lagoon", option)
			require.ErrorIs(err, client.ErrNotModified, "expected the If-None-Match option to match the database")
			require.Nil(db, "expected no database when the database is not modified")
		}

		stale := lamport.Scalar{PID: honutest.PID, VID: 99}
		db, err := cli.RetrieveDatabase(ctx, "lagoon", client.IfNoneMatch(stale))
		require.NoError(err, "expected a stale entity tag to retrieve the database")
		require.Equal(lagoon.ID, db.ID, "expected the database retrieved with a stale entity tag")

		_, err = cli.RetrieveDatabase(ctx, "honu", client.IfNoneMatch("*"))
		requireStatusError(s.T(), err, errors.ErrDatabaseNotFound)
	})
}
