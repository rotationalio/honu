package client_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
)

// Returns a duck with every field set.
func mallard() *Duck {
	return &Duck{
		Name:      "mallard",
		Species:   "dabbling duck",
		Wingspan:  0.95,
		Banded:    time.Date(2026, 4, 12, 7, 30, 0, 0, time.UTC),
		Tags:      []string{"dabbling", "migratory"},
		Sightings: map[string]int64{"pond": 12, "river": 3},
	}
}

// Requires that the decoded duck is the expected duck. The banding time is compared as
// an instant, since msgpack does not keep its location.
func requireDuck(t *testing.T, expected, actual *Duck) {
	t.Helper()
	require.True(t, expected.Banded.Equal(actual.Banded), "expected the banding time of the duck")

	e, a := *expected, *actual
	e.Banded, a.Banded = time.Time{}, time.Time{}
	require.Equal(t, e, a, "expected the fields of the duck")
}

// A Go value round-trips through EncodeMsgpack and DecodeMsgpack.
func TestMsgpackRoundTrip(t *testing.T) {
	duck := mallard()

	obj, err := client.EncodeMsgpack(duck)
	require.NoError(t, err, "could not encode the duck")
	require.Equal(t, mime.MSGPACK.ContentType(), obj.Metadata.MIME, "expected the object to have the msgpack MIME type")
	require.NotEmpty(t, obj.Data, "expected the document to be the encoded duck")

	decoded, err := client.DecodeMsgpack[Duck](obj)
	require.NoError(t, err, "could not decode the duck")
	requireDuck(t, duck, decoded)
}

// DecodeMsgpack fails for an object that is not a msgpack document of the value.
func TestDecodeMsgpackErrors(t *testing.T) {
	encoded, err := client.EncodeMsgpack(mallard())
	require.NoError(t, err, "could not encode the duck")
	msgpackMeta := func() *metadata.Metadata { return &metadata.Metadata{MIME: "application/msgpack"} }

	tests := []struct {
		name string
		obj  *client.Object
		err  error // the error, or nil if any error is expected
	}{
		{"NoMetadata", &client.Object{Data: encoded.Data}, client.ErrNotMsgpack},
		{"NoMIME", &client.Object{Metadata: &metadata.Metadata{}, Data: encoded.Data}, client.ErrNotMsgpack},
		{"NotMsgpack", &client.Object{Metadata: &metadata.Metadata{MIME: "application/json"}, Data: []byte(`{"name":"mallard"}`)}, client.ErrNotMsgpack},
		{"TrailingData", &client.Object{Metadata: msgpackMeta(), Data: append(append([]byte{}, encoded.Data...), 0xc0)}, client.ErrTrailingData},
		{"Truncated", &client.Object{Metadata: msgpackMeta(), Data: encoded.Data[:len(encoded.Data)-1]}, nil},
		{"Empty", &client.Object{Metadata: msgpackMeta()}, nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			duck, err := client.DecodeMsgpack[Duck](tc.obj)
			require.Nil(t, duck, "expected no duck with an error")
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected the error of the object")
				return
			}
			require.Error(t, err, "expected a document that is not a duck to be an error")
		})
	}
}

// A Go value stored as a msgpack object on a Honu server is decoded from the object
// when it is retrieved or listed.
func (s *clientSuite) TestMsgpackObject() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()
	s.createCollection(cli, "ducks")

	duck := mallard()
	obj, err := client.EncodeMsgpack(duck)
	require.NoError(err, "could not encode the duck")

	schema, err := metadata.ParseSchemaVersion("duck@1.0.0")
	require.NoError(err, "could not parse the schema")
	obj.Metadata.Schema = schema

	meta := s.createObject(cli, "ducks", obj)
	require.Equal(mime.MSGPACK.ContentType(), meta.MIME, "expected the server to store the msgpack MIME type")

	retrieved, err := cli.RetrieveObject(ctx, "ducks", meta.ObjectID)
	require.NoError(err, "could not retrieve the duck")
	decoded, err := client.DecodeMsgpack[Duck](retrieved)
	require.NoError(err, "could not decode the retrieved duck")
	requireDuck(s.T(), duck, decoded)

	listed := s.collect(cli.ListObjects(ctx, "ducks", nil))
	require.Len(listed, 1, "expected the duck to be listed")
	decoded, err = client.DecodeMsgpack[Duck](listed[0])
	require.NoError(err, "could not decode the listed duck")
	requireDuck(s.T(), duck, decoded)
}
