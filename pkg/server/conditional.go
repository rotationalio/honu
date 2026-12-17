package server

import (
	"net/http"
	"slices"
	"strings"
)

const headerIfNoneMatch = "If-None-Match"

// Writes 304 Not Modified with no body and returns true if the If-None-Match header
// of the request matches the ETag already set on the response, so that a client that
// holds the current version does not download it again. Returns false, and writes
// nothing, if the response has no ETag or if the header is missing, does not match, or
// is malformed; the caller then writes the full reply.
//
// Call it after the headers that describe the resource are set and after any 404 or
// 410 reply has been returned, since a 304 reply keeps the headers already set.
func notModified(w http.ResponseWriter, r *http.Request) bool {
	etag := w.Header().Get(headerETag)
	if etag == "" || !matchesIfNoneMatch(r.Header.Values(headerIfNoneMatch), etag) {
		return false
	}

	w.WriteHeader(http.StatusNotModified)
	return true
}

// Returns true if an If-None-Match header, given as its field values, matches the
// entity tag with the weak comparison of RFC 9110 section 8.8.3.2: W/"1.1" matches
// "1.1". The header is a comma-separated list of entity tags, or "*", which matches any
// current representation. A malformed header matches nothing, so that it is ignored
// rather than rejected (RFC 9110 section 13.1.2).
func matchesIfNoneMatch(values []string, etag string) bool {
	tags, star, ok := parseIfNoneMatch(values)
	if !ok {
		return false
	}

	if star {
		return true
	}

	etag = opaqueTag(etag)
	return slices.Contains(tags, etag)
}

// Parses the field values of an If-None-Match header into its opaque tags (the quoted
// part of each entity tag, quotes included, without the W/ prefix), and reports
// whether the header is "*". ok is false if the header is malformed.
func parseIfNoneMatch(values []string) (tags []string, star, ok bool) {
	for _, value := range values {
		for rest := value; ; {
			// Skip the whitespace and empty elements before the next entity tag.
			rest = strings.TrimLeft(rest, " \t,")
			if rest == "" {
				break
			}

			if rest[0] == '*' {
				star, rest = true, rest[1:]
			} else {
				rest = strings.TrimPrefix(rest, "W/")
				if rest == "" || rest[0] != '"' {
					return nil, false, false
				}

				// An opaque tag cannot contain a double quote, so the tag ends at the
				// next one.
				end := strings.IndexByte(rest[1:], '"')
				if end < 0 {
					return nil, false, false
				}
				tags, rest = append(tags, rest[:end+2]), rest[end+2:]
			}

			// An element ends at a comma or at the end of the value.
			rest = strings.TrimLeft(rest, " \t")
			if rest != "" && rest[0] != ',' {
				return nil, false, false
			}
		}
	}
	return tags, star, true
}

// Returns the opaque tag of an entity tag, without its W/ prefix if it is weak.
func opaqueTag(etag string) string {
	return strings.TrimPrefix(etag, "W/")
}
