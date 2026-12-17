package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMatchesIfNoneMatch(t *testing.T) {
	const etag = `"8.12"`

	testCases := []struct {
		name    string
		values  []string
		matches bool
	}{
		{"Missing", nil, false},
		{"Empty", []string{""}, false},
		{"Same", []string{`"8.12"`}, true},
		{"Different", []string{`"8.13"`}, false},
		{"Weak", []string{`W/"8.12"`}, true},
		{"WeakDifferent", []string{`W/"8.13"`}, false},
		{"Star", []string{"*"}, true},
		{"List", []string{`"1.1", "8.12"`}, true},
		{"ListNoSpace", []string{`"1.1","8.12"`}, true},
		{"ListDifferent", []string{`"1.1", W/"2.2"`}, false},
		{"ListWeak", []string{`"1.1", W/"8.12"`}, true},
		{"ListEmptyElements", []string{` , "8.12" ,, `}, true},
		{"SeveralFields", []string{`"1.1"`, `"8.12"`}, true},
		{"CommaInTag", []string{`"1,1", "8.12"`}, true},
		{"Unquoted", []string{`8.12`}, false},
		{"Unterminated", []string{`"8.12`}, false},
		{"TrailingData", []string{`"8.12"x`}, false},
		{"MissingComma", []string{`"1.1" "8.12"`}, false},
		{"LowercaseWeak", []string{`w/"8.12"`}, false},
		{"MalformedThenMatch", []string{`"1.1" x, "8.12"`}, false},
		{"MalformedField", []string{`garbage`, `"8.12"`}, false},
		{"StarWithMalformed", []string{`*, x`}, false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.matches, matchesIfNoneMatch(tc.values, etag), "unexpected match of %q with %s", tc.values, etag)
		})
	}

	t.Run("WeakETag", func(t *testing.T) {
		require.True(t, matchesIfNoneMatch([]string{`"8.12"`}, `W/"8.12"`), "expected the weak comparison to ignore the W/ prefix of the current ETag")
	})
}

func TestNotModified(t *testing.T) {
	testCases := []struct {
		name        string
		etag        string
		ifNoneMatch string
		modified    bool
	}{
		{"Match", `"8.12"`, `"8.12"`, false},
		{"NoMatch", `"8.12"`, `"8.11"`, true},
		{"NoHeader", `"8.12"`, "", true},
		{"NoETag", "", "*", true},
		{"Malformed", `"8.12"`, `8.12`, true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/db/reef", nil)
			if tc.ifNoneMatch != "" {
				req.Header.Set(headerIfNoneMatch, tc.ifNoneMatch)
			}

			rec := httptest.NewRecorder()
			if tc.etag != "" {
				rec.Header().Set(headerETag, tc.etag)
			}

			require.Equal(t, !tc.modified, notModified(rec, req), "unexpected result of notModified")
			if tc.modified {
				require.Equal(t, http.StatusOK, rec.Code, "expected no status to be written when the resource is modified")
				require.Empty(t, rec.Body.Bytes(), "expected no body to be written when the resource is modified")
				return
			}

			require.Equal(t, http.StatusNotModified, rec.Code, "expected a 304 reply when If-None-Match matches")
			require.Empty(t, rec.Body.Bytes(), "expected the 304 reply to have no body")
			require.Equal(t, tc.etag, rec.Header().Get(headerETag), "expected the 304 reply to keep the ETag")
		})
	}
}
