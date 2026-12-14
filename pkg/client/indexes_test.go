package client_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// Returns a JSON object with the document, and the object ID if it is not zero.
func jsonObject(objectID ulid.ULID, doc string) *client.Object {
	return &client.Object{
		Metadata: &metadata.Metadata{ObjectID: objectID, MIME: "application/json"},
		Data:     []byte(doc),
	}
}

// Returns a definition of an index on a STRING field, without an ID.
func stringIndex(name string, indexType metadata.IndexType, field string) *metadata.Index {
	return &metadata.Index{Name: name, Type: indexType, Field: &metadata.Field{Name: field, Type: metadata.StringField}}
}

// Creates the index with the client, failing the test if it cannot be created.
func (s *clientSuite) createIndex(cli client.Client, collection string, idx *metadata.Index) *metadata.Index {
	created, err := cli.CreateIndex(s.T().Context(), collection, idx)
	s.Require().NoError(err, "could not create the %q index in the %q collection", idx.Name, collection)
	return created
}

// A created index has the ID that the server derived from the collection ID and its
// name, and is filled from the objects the collection already holds: a unique index
// over duplicate values is not created. An invalid index lists every invalid field.
func (s *clientSuite) TestCreateIndex() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		ducks := s.createCollection(cli, "ducks")
		s.createObject(cli, "ducks", jsonObject(ulid.Zero, `{"band": "a1", "species": "teal"}`))
		s.createObject(cli, "ducks", jsonObject(ulid.Zero, `{"band": "a2", "species": "teal"}`))

		band := s.createIndex(cli, "ducks", stringIndex("band", metadata.UNIQUE, "band"))
		require.Equal(store.IndexID(ducks.ID, "band"), band.ID, "expected the ID to be derived from the collection ID and the index name")
		require.Equal(stringIndex("band", metadata.UNIQUE, "band").Field, band.Field, "expected the field of the created index")

		// Both objects have the same species, so a unique index cannot hold them.
		_, err := cli.CreateIndex(ctx, "ducks", stringIndex("species", metadata.UNIQUE, "species"))
		serr := &errors.StatusError{}
		require.True(errors.As(err, &serr), "expected a backfill that fails to be a status error")
		require.Equal(http.StatusConflict, serr.Code, "expected a unique violation in the backfill to be a conflict")
		require.Contains(serr.Message, `index "species"`, "expected the error to name the index")

		_, err = cli.RetrieveIndex(ctx, "ducks", "species")
		requireStatusError(s.T(), err, errors.ErrNoIndex)

		withID := stringIndex("species", metadata.INDEX, "species")
		withID.ID = ulid.MakeSecure()
		_, err = cli.CreateIndex(ctx, "ducks", withID)
		requireStatusError(s.T(), err, errors.ErrCreateID)

		_, err = cli.CreateIndex(ctx, "ducks", &metadata.Index{Name: "by species", Type: metadata.BLOOM})
		requireFields(s.T(), err, "name", "type", "field")

		_, err = cli.CreateIndex(ctx, "geese", stringIndex("band", metadata.UNIQUE, "band"))
		requireStatusError(s.T(), err, errors.ErrNoCollection)
	})
}

// The indexes of a collection are listed in the order they were created.
func (s *clientSuite) TestListIndexes() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		s.createCollection(cli, "ducks")
		list, err := cli.ListIndexes(ctx, "ducks")
		require.NoError(err, "could not list the indexes of a collection without indexes")
		require.Empty(list, "expected a collection without indexes to list none")

		band := s.createIndex(cli, "ducks", stringIndex("band", metadata.UNIQUE, "band"))
		species := s.createIndex(cli, "ducks", stringIndex("species", metadata.INDEX, "species"))

		list, err = cli.ListIndexes(ctx, "ducks")
		require.NoError(err, "could not list the indexes")
		require.Equal([]*metadata.Index{band, species}, list, "expected the created indexes in the order they were created")

		_, err = cli.ListIndexes(ctx, "geese")
		requireStatusError(s.T(), err, errors.ErrNoCollection)
	})
}

// An index is retrieved by its name, including a name that must be escaped, or by its
// ID.
func (s *clientSuite) TestRetrieveIndex() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		ducks := s.createCollection(cli, "ducks")
		band := s.createIndex(cli, "ducks", stringIndex("band", metadata.UNIQUE, "band"))
		cafe := s.createIndex(cli, "ducks", stringIndex("café", metadata.INDEX, "café"))

		for _, identifier := range []string{"band", band.ID.String()} {
			retrieved, err := cli.RetrieveIndex(ctx, ducks.ID.String(), identifier)
			require.NoError(err, "could not retrieve the index by %q", identifier)
			require.Equal(band, retrieved, "expected the index retrieved by %q", identifier)
		}

		retrieved, err := cli.RetrieveIndex(ctx, "ducks", "café")
		require.NoError(err, "could not retrieve the index by an escaped name")
		require.Equal(cafe, retrieved, "expected the index with the escaped name")

		_, err = cli.RetrieveIndex(ctx, "ducks", "species")
		requireStatusError(s.T(), err, errors.ErrNoIndex)
	})
}

// An update to an index, by its name or its ID, is accepted only if it changes nothing,
// and returns the stored index.
func (s *clientSuite) TestUpdateIndex() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		s.createCollection(cli, "ducks")
		band := s.createIndex(cli, "ducks", stringIndex("band", metadata.UNIQUE, "band"))

		for _, in := range []*metadata.Index{{Name: "band"}, {ID: band.ID}, band} {
			updated, err := cli.UpdateIndex(ctx, "ducks", in)
			require.NoError(err, "could not update the index with an update that changes nothing")
			require.Equal(band, updated, "expected the update to return the stored index")
		}

		_, err := cli.UpdateIndex(ctx, "ducks", &metadata.Index{ID: band.ID, Name: "ring", Type: metadata.INDEX})
		requireFields(s.T(), err, "name", "type")

		_, err = cli.UpdateIndex(ctx, "ducks", &metadata.Index{Name: "species"})
		requireStatusError(s.T(), err, errors.ErrNoIndex)
	})
}

// An index is dropped by its name or by its ID, and is then not found.
func (s *clientSuite) TestDeleteIndex() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		s.createCollection(cli, "ducks")
		s.createIndex(cli, "ducks", stringIndex("band", metadata.UNIQUE, "band"))
		species := s.createIndex(cli, "ducks", stringIndex("species", metadata.INDEX, "species"))

		require.NoError(cli.DeleteIndex(ctx, "ducks", "band"), "could not drop the index by name")
		_, err := cli.RetrieveIndex(ctx, "ducks", "band")
		requireStatusError(s.T(), err, errors.ErrNoIndex)
		requireStatusError(s.T(), cli.DeleteIndex(ctx, "ducks", "band"), errors.ErrNoIndex)

		require.NoError(cli.DeleteIndex(ctx, "ducks", species.ID.String()), "could not drop the index by ID")
		list, err := cli.ListIndexes(ctx, "ducks")
		require.NoError(err, "could not list the indexes")
		require.Empty(list, "expected the dropped indexes not to be listed")
	})
}

// One index, or every index of a collection, is rebuilt.
func (s *clientSuite) TestReindex() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		s.createCollection(cli, "ducks")
		s.createObject(cli, "ducks", jsonObject(ulid.Zero, `{"band": "a1"}`))
		band := s.createIndex(cli, "ducks", stringIndex("band", metadata.UNIQUE, "band"))

		require.NoError(cli.Reindex(ctx, "ducks", "band"), "could not rebuild the index by name")
		require.NoError(cli.Reindex(ctx, "ducks", band.ID.String()), "could not rebuild the index by ID")
		require.NoError(cli.Reindex(ctx, "ducks", ""), "could not rebuild every index of the collection")

		requireStatusError(s.T(), cli.Reindex(ctx, "ducks", "species"), errors.ErrNoIndex)
		requireStatusError(s.T(), cli.Reindex(ctx, "geese", ""), errors.ErrNoCollection)
	})
}

// Requires that the error is a 400 status error that lists exactly the invalid fields.
func requireFields(t *testing.T, err error, fields ...string) {
	t.Helper()
	serr := &errors.StatusError{}
	require.True(t, errors.As(err, &serr), "expected %v to be a status error", err)
	require.Equal(t, http.StatusBadRequest, serr.Code, "expected invalid fields to be a bad request")

	names := make([]string, 0, len(serr.Fields))
	for _, field := range serr.Fields {
		names = append(names, field.Field)
	}
	require.Equal(t, fields, names, "expected the invalid fields to be listed")
}
