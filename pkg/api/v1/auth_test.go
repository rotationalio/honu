package api_test

import (
	"testing"
	"time"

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
