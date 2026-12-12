package api_test

import (
	"testing"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani"
)

func TestCountReplyLani(t *testing.T) {
	count := func() lani.Decodable { return &api.CountReply{} }
	requireLaniRoundTrip(t, []laniCase{
		{"Empty", &api.CountReply{}, count},
		{"Count", &api.CountReply{Count: 1 << 40}, count},
	})
}
