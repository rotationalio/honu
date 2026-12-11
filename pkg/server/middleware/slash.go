package middleware

import (
	"net/http"
	"path"
	"strings"
)

// RedirectTrailingSlash redirects a request whose path ends in a slash to the same
// path without it, keeping the query, because no route ends in a slash. GET and HEAD
// requests are redirected with 301 Moved Permanently; other methods with 308 Permanent
// Redirect, so that the client repeats the method and body.
//
// The redirect path is cleaned, so that a path such as "//example.com/" redirects to
// "/example.com" on this server rather than to another host.
func RedirectTrailingSlash(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || !strings.HasSuffix(r.URL.Path, "/") {
			next.ServeHTTP(w, r)
			return
		}

		u := *r.URL
		u.Path = path.Clean(u.Path)
		u.RawPath = ""

		code := http.StatusPermanentRedirect
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			code = http.StatusMovedPermanently
		}

		http.Redirect(w, r, u.RequestURI(), code)
	})
}
