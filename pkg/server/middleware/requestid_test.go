package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/tracing"
	"go.rtnl.ai/ulid"
)

func TestRequestID(t *testing.T) {
	tests := []struct {
		name   string
		header []string // the X-Request-ID headers sent by the client
		reused string   // the request ID that is reused, empty if one is generated
	}{
		{"ULID", []string{"01KC5Q4ZJ2Y3M9N8P7R6S5T4V3"}, "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3"},
		{"UUID", []string{"0b5b4cde-0b2c-4f0a-9d7e-7d1a3c9f2e10"}, "0b5b4cde-0b2c-4f0a-9d7e-7d1a3c9f2e10"},
		{"Punctuation", []string{"gds:replica-1/req.42_~!"}, "gds:replica-1/req.42_~!"},
		{"MaxLength", []string{strings.Repeat("a", maxRequestIDLength)}, strings.Repeat("a", maxRequestIDLength)},
		{"FirstOfMany", []string{"first", "second"}, "first"},
		{"Missing", nil, ""},
		{"Empty", []string{""}, ""},
		{"TooLong", []string{strings.Repeat("a", maxRequestIDLength+1)}, ""},
		{"Space", []string{"request id"}, ""},
		{"Tab", []string{"request\tid"}, ""},
		{"Newline", []string{"request\nid"}, ""},
		{"Null", []string{"request\x00id"}, ""},
		{"Delete", []string{"request\x7fid"}, ""},
		{"NonASCII", []string{"café"}, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var seen string
			var ok bool
			h := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen, ok = tracing.RequestID(r.Context())
			}))

			r := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
			for _, value := range tc.header {
				r.Header.Add(tracing.RequestIDHeader, value)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			require.True(t, ok, "expected every request to have a request ID in its context")
			require.Equal(t, seen, w.Header().Get(tracing.RequestIDHeader), "expected the request ID in the context to be sent back to the client")

			if tc.reused != "" {
				require.Equal(t, tc.reused, seen, "expected a valid request ID from the client to be reused")
				return
			}

			_, err := ulid.Parse(seen)
			require.NoError(t, err, "expected a generated ULID when the client's request ID is missing or invalid")
		})
	}

	t.Run("Unique", func(t *testing.T) {
		ids := make(map[string]struct{})
		h := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		for range 10 {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/status", nil))
			ids[w.Header().Get(tracing.RequestIDHeader)] = struct{}{}
		}
		require.Len(t, ids, 10, "expected a different request ID to be generated for each request")
	})
}
