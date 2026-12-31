package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani"
)

func TestReplyLani(t *testing.T) {
	reply := func() lani.Decodable { return &api.Reply{} }
	requireLaniRoundTrip(t, []laniCase{
		{"empty", &api.Reply{}, reply},
		{"success", &api.Reply{Success: true}, reply},
		{"error", &api.Reply{Error: "collection with specified ID or name does not exist"}, reply},
		{"not acceptable", &api.Reply{Error: "content type in accept header not available"}, reply},
		{"detail errors", &api.Reply{
			Error: "2 validation errors occurred",
			ErrorDetail: api.ErrorDetail{
				{Field: "name", Error: "identifier names cannot be empty"},
				{Field: "owner", Error: "owner is required"},
			},
		}, reply},
		{"nil detail error", &api.Reply{
			Error:       "1 validation errors occurred",
			ErrorDetail: api.ErrorDetail{nil, {Field: "name", Error: "invalid"}},
		}, reply},
	})
}

func TestStatusReplyLani(t *testing.T) {
	status := func() lani.Decodable { return &api.StatusReply{} }
	requireLaniRoundTrip(t, []laniCase{
		{"empty", &api.StatusReply{}, status},
		{"status only", &api.StatusReply{Status: "ok"}, status},
		{"full", &api.StatusReply{Status: "ok", Uptime: "1h2m3.004s", Version: "1.0.0-beta.1 (a1b2c3d)"}, status},
	})
}

// A reply without detail errors leaves them out of msgpack whether the list is nil or
// empty, as it does in JSON.
func TestReplyOmitEmptyErrorsMsgpack(t *testing.T) {
	unset, err := (&api.Reply{Success: true}).MarshalMsg(nil)
	require.NoError(t, err, "a reply without detail errors must encode as msgpack")

	empty, err := (&api.Reply{Success: true, ErrorDetail: api.ErrorDetail{}}).MarshalMsg(nil)
	require.NoError(t, err, "a reply with empty detail errors must encode as msgpack")
	require.Equal(t, unset, empty, "empty and nil detail errors must encode as the same bytes")
}
