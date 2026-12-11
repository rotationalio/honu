package api_test

import (
	"testing"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/lani"
)

func TestStreamStatusLani(t *testing.T) {
	status := func() lani.Decodable { return &api.StreamStatus{} }
	requireLaniRoundTrip(t, []laniCase{
		{"Empty", &api.StreamStatus{}, status},
		{"Complete", &api.StreamStatus{Code: 200, Count: 1024}, status},
		{"Error", &api.StreamStatus{Code: 500, Message: "internal server error", Count: 3}, status},
	})
}
