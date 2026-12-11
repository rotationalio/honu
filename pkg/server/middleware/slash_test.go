package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	. "go.rtnl.ai/honu/pkg/server/middleware"
)

func TestRedirectTrailingSlash(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		target   string
		status   int    // the status code of the reply
		location string // the redirect location, empty if the request is not redirected
	}{
		{"root", http.MethodGet, "/", http.StatusOK, ""},
		{"no slash", http.MethodGet, "/v1/collections", http.StatusOK, ""},
		{"no slash with query", http.MethodGet, "/v1/collections?q=1", http.StatusOK, ""},
		{"get", http.MethodGet, "/v1/collections/", http.StatusMovedPermanently, "/v1/collections"},
		{"head", http.MethodHead, "/v1/collections/", http.StatusMovedPermanently, "/v1/collections"},
		{"post", http.MethodPost, "/v1/collections/", http.StatusPermanentRedirect, "/v1/collections"},
		{"put", http.MethodPut, "/v1/collections/ducks/", http.StatusPermanentRedirect, "/v1/collections/ducks"},
		{"delete", http.MethodDelete, "/v1/collections/ducks/?operation=drop", http.StatusPermanentRedirect, "/v1/collections/ducks?operation=drop"},
		{"query", http.MethodGet, "/v1/collections/?q=1&r=2", http.StatusMovedPermanently, "/v1/collections?q=1&r=2"},
		{"several slashes", http.MethodGet, "/v1/collections///", http.StatusMovedPermanently, "/v1/collections"},
		{"other host", http.MethodGet, "//example.com/", http.StatusMovedPermanently, "/example.com"},
		{"dot segments", http.MethodGet, "/v1/../collections/", http.StatusMovedPermanently, "/collections"},
	}

	calls := &Calls{}
	h := RedirectTrailingSlash(MakeTestHandler(calls))

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.calls
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, nil))

			require.Equal(t, tc.status, w.Code, "the reply should have the expected status code")
			require.Equal(t, tc.location, w.Header().Get("Location"), "the redirect should keep the query and remove the trailing slash")
			if tc.location == "" {
				require.Equal(t, before+1, calls.calls, "a request without a trailing slash should be passed to the handler")
			} else {
				require.Equal(t, before, calls.calls, "a redirected request should not be passed to the handler")
			}
		})
	}
}
