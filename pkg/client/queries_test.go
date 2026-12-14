package client_test

import (
	"net/http"
	"slices"
	"time"

	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/ulid"
)

// Creates a turtles collection with a UNIQUE tag index and INT length and TIME seen
// indexes, and four objects in object ID order, of which the last is deleted. Returns
// the IDs of the objects.
func (s *clientSuite) createTurtles(cli client.Client) []ulid.ULID {
	require := s.Require()
	ctx := s.T().Context()

	_, err := cli.CreateCollection(ctx, &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{
		stringIndex("tag", metadata.UNIQUE, "tag"),
		{Name: "length", Type: metadata.INDEX, Field: &metadata.Field{Name: "length", Type: metadata.IntField}},
		{Name: "seen", Type: metadata.INDEX, Field: &metadata.Field{Name: "seen", Type: metadata.TimeField}},
	}})
	require.NoError(err, "could not create the turtles collection")

	ids := make([]ulid.ULID, 4)
	for i := range ids {
		ids[i] = ulid.MakeSecure()
	}
	slices.SortFunc(ids, func(a, b ulid.ULID) int { return a.Compare(b) })

	docs := []string{
		`{"tag": "leatherback", "length": 180, "seen": "2026-12-16T00:00:00Z"}`,
		`{"tag": "loggerhead", "length": 95, "seen": "2026-12-14T00:00:00Z"}`,
		`{"tag": "green", "length": 95, "seen": "2026-12-15T00:00:00Z"}`,
		`{"tag": "olive", "length": 70}`,
	}
	for i, id := range ids {
		s.createObject(cli, "turtles", jsonObject(id, docs[i]))
	}
	require.NoError(cli.DeleteObject(ctx, "turtles", ids[3]), "could not delete the olive turtle")
	return ids
}

// A query yields the live objects that match it in index order, by value and then by
// object ID, with their documents unless NoData is set.
func (s *clientSuite) TestQueryIndex() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()

	ids := s.createTurtles(cli)
	leatherback, loggerhead, green := ids[0], ids[1], ids[2]

	tests := []struct {
		name     string
		index    string
		query    *client.IndexQuery
		expected []ulid.ULID
	}{
		{"Exact", "tag", &client.IndexQuery{Value: "green"}, []ulid.ULID{green}},
		{"ExactDeleted", "tag", &client.IndexQuery{Value: "olive"}, nil},
		{"ExactShared", "length", &client.IndexQuery{Value: int64(95)}, []ulid.ULID{loggerhead, green}},
		{"Prefix", "tag", &client.IndexQuery{Prefix: "l"}, []ulid.ULID{leatherback, loggerhead}},
		{"Range", "length", &client.IndexQuery{Start: int64(90), End: int64(180)}, []ulid.ULID{loggerhead, green}},
		{"OpenStart", "length", &client.IndexQuery{End: int64(100)}, []ulid.ULID{loggerhead, green}},
		{"OpenEnd", "length", &client.IndexQuery{Start: int64(100)}, []ulid.ULID{leatherback}},
		{"TimeRange", "seen", &client.IndexQuery{Start: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)}, []ulid.ULID{green}},
		{"WholeIndex", "seen", nil, []ulid.ULID{loggerhead, green, leatherback}},
		{"ByID", indexID(s, cli, "tag"), &client.IndexQuery{Value: "leatherback"}, []ulid.ULID{leatherback}},
	}

	// The cases share the collection, so they are not subtests, which drop every
	// collection when they end.
	for _, tc := range tests {
		objects := s.collect(cli.QueryIndex(ctx, "turtles", tc.index, tc.query))
		require.Equal(tc.expected, objectIDsOrNil(objects), "expected the objects that match the %s query in index order", tc.name)
		for _, obj := range objects {
			require.NotEmpty(obj.Data, "expected each object of the %s query with its document", tc.name)
		}
	}

	objects := s.collect(cli.QueryIndex(ctx, "turtles", "length", &client.IndexQuery{Value: int64(95), NoData: true}))
	require.Equal([]ulid.ULID{loggerhead, green}, objectIDs(objects), "expected the matching objects without their documents")
	for _, obj := range objects {
		require.Empty(obj.Data, "expected no document with NoData")
		require.Equal("application/json", obj.Metadata.MIME, "expected the metadata of each object with NoData")
	}
}

// A query can be stopped early, which closes its stream, and the client can still be
// used afterwards.
func (s *clientSuite) TestQueryIndexStopEarly() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()

	ids := s.createTurtles(cli)
	for obj, err := range cli.QueryIndex(ctx, "turtles", "seen", nil) {
		require.NoError(err, "could not read the first object of the query")
		require.Equal(ids[1], obj.Metadata.ObjectID, "expected the earliest sighting first")
		break
	}

	objects := s.collect(cli.QueryIndex(ctx, "turtles", "seen", nil))
	require.Len(objects, 3, "expected a query after one that stopped early to yield every object")
}

// A query that cannot be sent, or that the server rejects, ends with an error before
// any object is yielded.
func (s *clientSuite) TestQueryIndexErrors() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()
	s.createTurtles(cli)

	// Requires that the query yields only an error, and returns it.
	queryError := func(collection, idx string, query *client.IndexQuery) (err error) {
		var count int
		for obj, qerr := range cli.QueryIndex(ctx, collection, idx, query) {
			require.Nil(obj, "expected no object with the error")
			err = qerr
			count++
		}
		require.Equal(1, count, "expected the query to yield exactly one error")
		return err
	}

	err := queryError("turtles", "length", &client.IndexQuery{Value: 95})
	require.ErrorIs(err, index.ErrFormatValue, "expected an int value to be rejected before the request is sent")

	err = queryError("turtles", "length", &client.IndexQuery{Value: "long"})
	serr := &errors.StatusError{}
	require.True(errors.As(err, &serr), "expected a value that cannot be used with the index to be a status error")
	require.Equal(http.StatusBadRequest, serr.Code, "expected a value of the wrong type to be a bad request")
	require.Contains(serr.Message, `index "length"`, "expected the error to name the index")

	err = queryError("turtles", "tag", &client.IndexQuery{Value: "green", Prefix: "g"})
	requireFields(s.T(), err, "value or prefix")

	requireStatusError(s.T(), queryError("turtles", "species", nil), errors.ErrNoIndex)
	requireStatusError(s.T(), queryError("tortoises", "tag", nil), errors.ErrNoCollection)
}

// A unique lookup returns the object with the value, or a not found error if no live
// object has it.
func (s *clientSuite) TestLookupUnique() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()
	ids := s.createTurtles(cli)

	obj, err := cli.LookupUnique(ctx, "turtles", "tag", "loggerhead")
	require.NoError(err, "could not look up the tag")
	require.Equal(ids[1], obj.Metadata.ObjectID, "expected the object with the tag")
	require.JSONEq(`{"tag": "loggerhead", "length": 95, "seen": "2026-12-14T00:00:00Z"}`, string(obj.Data), "expected the document of the object")

	_, err = cli.LookupUnique(ctx, "turtles", "tag", "kemp")
	requireStatusError(s.T(), err, errors.ErrNotFound)

	_, err = cli.LookupUnique(ctx, "turtles", "tag", "olive")
	requireStatusError(s.T(), err, errors.ErrNotFound)

	_, err = cli.LookupUnique(ctx, "turtles", "species", "green")
	requireStatusError(s.T(), err, errors.ErrNoIndex)
}

// Returns the ID of the index of the turtles collection.
func indexID(s *clientSuite, cli client.Client, name string) string {
	idx, err := cli.RetrieveIndex(s.T().Context(), "turtles", name)
	s.Require().NoError(err, "could not retrieve the %q index", name)
	return idx.ID.String()
}

// Returns the object IDs of the objects, or nil if there are none.
func objectIDsOrNil(objects []*client.Object) []ulid.ULID {
	if len(objects) == 0 {
		return nil
	}
	return objectIDs(objects)
}
