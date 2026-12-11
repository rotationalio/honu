package api_test

import (
	"testing"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani"
)

func TestRestoreRequestLani(t *testing.T) {
	restore := func() lani.Decodable { return &api.RestoreRequest{} }
	requireLaniRoundTrip(t, []laniCase{
		{"Empty", &api.RestoreRequest{}, restore},
		{"Version", &api.RestoreRequest{Version: "8.12"}, restore},
	})
}
