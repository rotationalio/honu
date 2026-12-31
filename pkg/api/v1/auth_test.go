package api_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani"
)

// The authentication types round trip through lani. The expiry is whole seconds in UTC,
// as the replies carry it, so that it compares equal after decoding.
func TestAuthLani(t *testing.T) {
	expires := time.Date(2026, time.December, 21, 13, 0, 0, 0, time.UTC)

	requireLaniRoundTrip(t, []laniCase{
		{"AuthenticateRequest-full", &api.AuthenticateRequest{Username: "ada", Password: "lovelace analytical engine"}, func() lani.Decodable { return &api.AuthenticateRequest{} }},
		{"AuthenticateRequest-empty", &api.AuthenticateRequest{}, func() lani.Decodable { return &api.AuthenticateRequest{} }},
		{"AuthenticateReply-full", &api.AuthenticateReply{Token: "header.claims.signature", Expires: expires}, func() lani.Decodable { return &api.AuthenticateReply{} }},
	})
}

// The expiry decodes from msgpack in UTC, whatever the time zone of the machine.
func TestAuthenticateReplyMsgpackUTC(t *testing.T) {
	expires := time.Date(2026, time.December, 21, 13, 0, 0, 0, time.FixedZone("EST", -5*60*60))

	data, err := (&api.AuthenticateReply{Token: "token", Expires: expires}).MarshalMsg(nil)
	require.NoError(t, err, "the reply must encode as msgpack")

	reply := &api.AuthenticateReply{}
	_, err = reply.UnmarshalMsg(data)
	require.NoError(t, err, "the reply must decode from msgpack")
	require.Equal(t, expires.UTC(), reply.Expires, "the expiry must decode as the same instant in UTC")
}
