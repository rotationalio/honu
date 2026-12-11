package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani"
)

// lani.Marshal returns an error if a value does not encode exactly Size() bytes, so a
// round trip checks Size as well as Encode and Decode.
func TestReplyLani(t *testing.T) {
	tests := []struct {
		name  string
		reply *api.Reply
	}{
		{"empty", &api.Reply{}},
		{"success", &api.Reply{Success: true}},
		{"error", &api.Reply{Error: "collection with specified ID or name does not exist"}},
		{"not acceptable", &api.NotAcceptable},
		{"detail errors", &api.Reply{
			Error: "2 validation errors occurred",
			ErrorDetail: api.ErrorDetail{
				{Field: "name", Error: "identifier names cannot be empty"},
				{Field: "owner", Error: "owner is required"},
			},
		}},
		{"nil detail error", &api.Reply{
			Error:       "1 validation errors occurred",
			ErrorDetail: api.ErrorDetail{nil, {Field: "name", Error: "invalid"}},
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := lani.Marshal(tc.reply)
			require.NoError(t, err, "expected the reply to encode exactly Size() bytes")

			out := &api.Reply{}
			require.NoError(t, lani.Unmarshal(data, out), "expected the reply to decode")
			require.Equal(t, tc.reply, out, "expected the reply to round trip without loss")

			// Every truncation of the frame must fail to decode rather than decode a
			// partial reply.
			for i := range len(data) - 1 {
				require.Error(t, lani.Unmarshal(data[:i+1], &api.Reply{}), "expected a frame truncated to %d bytes not to decode", i+1)
			}
		})
	}
}

func TestStatusReplyLani(t *testing.T) {
	tests := []struct {
		name  string
		reply *api.StatusReply
	}{
		{"empty", &api.StatusReply{}},
		{"status only", &api.StatusReply{Status: "ok"}},
		{"full", &api.StatusReply{Status: "ok", Uptime: "1h2m3.004s", Version: "1.0.0-beta.1 (a1b2c3d)"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := lani.Marshal(tc.reply)
			require.NoError(t, err, "expected the status reply to encode exactly Size() bytes")

			out := &api.StatusReply{}
			require.NoError(t, lani.Unmarshal(data, out), "expected the status reply to decode")
			require.Equal(t, tc.reply, out, "expected the status reply to round trip without loss")

			for i := range len(data) - 1 {
				require.Error(t, lani.Unmarshal(data[:i+1], &api.StatusReply{}), "expected a frame truncated to %d bytes not to decode", i+1)
			}
		})
	}
}

// The stream and object replies round trip through lani and do not decode from a
// truncated frame.
func TestObjectRepliesLani(t *testing.T) {
	tests := []struct {
		name string
		in   lani.Encodable
		out  func() lani.Decodable
	}{
		{"EmptyStreamStatus", &api.StreamStatus{}, func() lani.Decodable { return &api.StreamStatus{} }},
		{"StreamStatus", &api.StreamStatus{Code: 200, Count: 1024}, func() lani.Decodable { return &api.StreamStatus{} }},
		{"StreamStatusError", &api.StreamStatus{Code: 500, Message: "internal server error", Count: 3}, func() lani.Decodable { return &api.StreamStatus{} }},
		{"EmptyRestoreRequest", &api.RestoreRequest{}, func() lani.Decodable { return &api.RestoreRequest{} }},
		{"RestoreRequest", &api.RestoreRequest{Version: "8.12"}, func() lani.Decodable { return &api.RestoreRequest{} }},
		{"EmptyCountReply", &api.CountReply{}, func() lani.Decodable { return &api.CountReply{} }},
		{"CountReply", &api.CountReply{Count: 1 << 40}, func() lani.Decodable { return &api.CountReply{} }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := lani.Marshal(tc.in)
			require.NoError(t, err, "expected the reply to encode exactly Size() bytes")

			out := tc.out()
			require.NoError(t, lani.Unmarshal(data, out), "expected the reply to decode")
			require.Equal(t, tc.in, out, "expected the reply to round trip without loss")

			for i := range len(data) - 1 {
				require.Error(t, lani.Unmarshal(data[:i+1], tc.out()), "expected a frame truncated to %d bytes not to decode", i+1)
			}
		})
	}
}
