package client_test

import (
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
)

// IfNoneMatch rejects a string that is not a version or the wildcard, and a nil version,
// before the request is sent, so the retrieve fails with ErrInvalidETag.
func (s *clientSuite) TestIfNoneMatchInvalid() {
	require := s.Require()
	ctx := s.T().Context()
	cli := s.client()
	s.createCollection(cli, "ducks")
	objectID := ulid.MakeSecure()

	var nilVersion *lamport.Scalar
	for _, option := range []client.RequestOption{
		client.IfNoneMatch(""),
		client.IfNoneMatch("8"),
		client.IfNoneMatch("8."),
		client.IfNoneMatch(".8"),
		client.IfNoneMatch("8.x"),
		client.IfNoneMatch("-1.2"),
		client.IfNoneMatch("8.1.2"),
		client.IfNoneMatch(" 8.1"),
		client.IfNoneMatch(`"8.1"`),
		client.IfNoneMatch("W/8.1"),
		client.IfNoneMatch("8.1", "8.x"),
		client.IfNoneMatch(nilVersion),
	} {
		_, err := cli.RetrieveObject(ctx, "ducks", objectID, option)
		require.ErrorIs(err, client.ErrInvalidETag, "expected the invalid If-None-Match to be rejected before the request")
	}
}

// IfNoneMatch quotes a version into a strong entity tag, whether the version is given as
// a lamport.Scalar, a pointer to one, or a string in the form PID.VID. Scalar values and
// strings are equivalent, so a matching tag returns ErrNotModified in each form.
func (s *clientSuite) TestIfNoneMatchForms() {
	s.eachFormat(func(cli client.Client) {
		require := s.Require()
		ctx := s.T().Context()

		ducks := s.createCollection(cli, "ducks")
		version := ducks.Version.Scalar

		for _, option := range []client.RequestOption{
			client.IfNoneMatch(version),
			client.IfNoneMatch(&version),
			client.IfNoneMatch(version.String()),
		} {
			collection, err := cli.RetrieveCollection(ctx, "ducks", option)
			require.ErrorIs(err, client.ErrNotModified, "expected each form of the version to match the collection")
			require.Nil(collection, "expected no collection when it is not modified")
		}
	})
}
