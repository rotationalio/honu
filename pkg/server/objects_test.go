package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

func TestFormatETag(t *testing.T) {
	tests := []struct {
		version  lamport.Scalar
		expected string
	}{
		{lamport.Scalar{PID: 8, VID: 12}, `"8.12"`},
		{lamport.Scalar{}, `"0.0"`},
		{lamport.Scalar{PID: 4294967295, VID: 18446744073709551615}, `"4294967295.18446744073709551615"`},
	}

	for _, tc := range tests {
		t.Run(tc.expected, func(t *testing.T) {
			etag := formatETag(tc.version)
			require.Equal(t, tc.expected, etag, "expected the ETag to be the quoted version")

			// The ETag is accepted back as an If-Match precondition.
			r := httptest.NewRequest(http.MethodPut, "/", nil)
			r.Header.Set(headerIfMatch, etag)
			version, err := parseIfMatch(r)
			require.NoError(t, err, "expected the ETag to be a valid If-Match value")
			require.Equal(t, &tc.version, version, "expected the ETag to round trip through If-Match")
		})
	}
}

func TestParseIfMatch(t *testing.T) {
	tests := []struct {
		name     string
		values   []string // the If-Match header values; nil for no header
		expected *lamport.Scalar
		err      error
	}{
		{name: "Missing", values: nil},
		{name: "Any", values: []string{"*"}},
		{name: "Version", values: []string{`"8.12"`}, expected: &lamport.Scalar{PID: 8, VID: 12}},
		{name: "Whitespace", values: []string{` "8.12" `}, expected: &lamport.Scalar{PID: 8, VID: 12}},
		{name: "Weak", values: []string{`W/"8.12"`}, err: errors.ErrInvalidETag},
		{name: "Unquoted", values: []string{`8.12`}, err: errors.ErrInvalidETag},
		{name: "OneQuote", values: []string{`"`}, err: errors.ErrInvalidETag},
		{name: "Empty", values: []string{`""`}, err: errors.ErrInvalidETag},
		{name: "NotAVersion", values: []string{`"abc"`}, err: errors.ErrInvalidETag},
		{name: "TooLarge", values: []string{`"1.18446744073709551616"`}, err: errors.ErrInvalidETag},
		{name: "List", values: []string{`"8.12", "8.13"`}, err: errors.ErrInvalidETag},
		{name: "TwoHeaders", values: []string{`"8.12"`, `"8.13"`}, err: errors.ErrInvalidETag},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "/", nil)
			for _, value := range tc.values {
				r.Header.Add(headerIfMatch, value)
			}

			version, err := parseIfMatch(r)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected an If-Match that is not a single strong version ETag to be rejected")
				require.Nil(t, version, "expected no version when If-Match is rejected")
				return
			}

			require.NoError(t, err, "expected the If-Match header to be accepted")
			require.Equal(t, tc.expected, version, "expected the version in If-Match, or nil if any version matches")
		})
	}
}

func TestParseVersionAndObjectID(t *testing.T) {
	t.Run("Version", func(t *testing.T) {
		version, err := parseVersion("8.12")
		require.NoError(t, err, "expected a PID.VID version to parse")
		require.Equal(t, lamport.Scalar{PID: 8, VID: 12}, version, "expected the parsed version")

		for _, value := range []string{"", "8", "8.", ".12", "a.b", "8.12.1", "4294967296.1", "1.18446744073709551616"} {
			_, err := parseVersion(value)
			require.ErrorIs(t, err, errors.ErrInvalidVersion, "expected %q not to parse as a version", value)
		}
	})

	t.Run("ObjectID", func(t *testing.T) {
		expected := ulid.MakeSecure()
		id, err := parseObjectID(expected.String())
		require.NoError(t, err, "expected a ULID to parse as an object ID")
		require.Equal(t, expected, id, "expected the parsed object ID")

		for _, value := range []string{"", "ducks", "01M9K085GVYA344QNPMG43KKN", ulid.Zero.String()} {
			_, err := parseObjectID(value)
			require.ErrorIs(t, err, errors.ErrInvalidObjectID, "expected %q not to parse as an object ID", value)
		}
	})
}

func TestWriteObject(t *testing.T) {
	created := time.Date(2026, 12, 1, 8, 30, 0, 123456789, time.UTC)
	modified := time.Date(2026, 12, 11, 17, 45, 30, 0, time.UTC)

	// Returns a stored object with the given document, MIME type, and tombstone flag.
	newObject := func(t *testing.T, data []byte, mimeType string, tombstone bool) (object.Object, *metadata.Metadata) {
		meta := &metadata.Metadata{
			ObjectID:     ulid.MakeSecure(),
			CollectionID: ulid.MakeSecure(),
			Version: &metadata.Version{
				Scalar:    lamport.Scalar{PID: 8, VID: 12},
				Region:    region.DEVELOPMENT,
				Tombstone: tombstone,
				Created:   modified,
			},
			MIME:     mimeType,
			Created:  created,
			Modified: modified,
		}

		obj, err := object.Marshal(meta, data)
		require.NoError(t, err, "could not marshal the object")
		return obj, meta
	}

	tests := []struct {
		name      string
		method    string
		accept    string
		data      []byte
		mimeType  string
		tombstone bool
		lani      bool // true if the object is written as a lani frame
	}{
		{name: "Document", method: http.MethodGet, data: []byte(`{"color":"green"}`), mimeType: "application/json"},
		{name: "AcceptAny", method: http.MethodGet, accept: "*/*", data: []byte(`{"color":"green"}`), mimeType: "application/json"},
		{name: "OtherAccept", method: http.MethodGet, accept: "text/plain", data: []byte("\x01\x02"), mimeType: "application/octet-stream"},
		{name: "EmptyDocument", method: http.MethodGet, data: []byte{}, mimeType: "application/json"},
		{name: "Lani", method: http.MethodGet, accept: "application/honu+lani", data: []byte(`{"color":"green"}`), mimeType: "application/json", lani: true},
		{name: "LaniInList", method: http.MethodGet, accept: "application/json, application/honu+lani;q=0.9", data: []byte(`{"color":"green"}`), mimeType: "application/json", lani: true},
		{name: "LaniEmptyDocument", method: http.MethodGet, accept: "application/honu+lani", data: []byte{}, mimeType: "application/json", lani: true},
		{name: "HeadDocument", method: http.MethodHead, data: []byte(`{"color":"green"}`), mimeType: "application/json"},
		{name: "HeadLani", method: http.MethodHead, accept: "application/honu+lani", data: []byte(`{"color":"green"}`), mimeType: "application/json", lani: true},
		{name: "HeadTombstone", method: http.MethodHead, data: nil, mimeType: "", tombstone: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj, meta := newObject(t, tc.data, tc.mimeType, tc.tombstone)

			r := httptest.NewRequest(tc.method, "/", nil)
			if tc.accept != "" {
				r.Header.Set("Accept", tc.accept)
			}

			w := httptest.NewRecorder()
			require.NoError(t, writeObject(w, r, http.StatusOK, obj), "could not write the object")
			require.Equal(t, http.StatusOK, w.Code, "expected the status code to be written")

			// The headers describe the version, for GET and HEAD alike.
			header := w.Header()
			require.Equal(t, `"8.12"`, header.Get(headerETag), "expected the ETag to be the version")
			require.Equal(t, "Fri, 11 Dec 2026 17:45:30 GMT", header.Get(headerLastModified), "expected Last-Modified to be the modification time")
			require.Equal(t, "2026-12-01T08:30:00.123456789Z", header.Get(api.HeaderCreated), "expected the creation time in RFC 3339 format")
			require.Equal(t, meta.ObjectID.String(), header.Get(api.HeaderObjectID), "expected the object ID header")

			// The body that a GET writes; HEAD writes no body but the same length.
			var body []byte
			switch {
			case tc.lani:
				require.Equal(t, "application/honu+lani", header.Get("Content-Type"), "expected the lani content type")
				var buf bytes.Buffer
				_, err := lani.WriteFrame(&buf, obj)
				require.NoError(t, err, "could not write the expected frame")
				body = buf.Bytes()
			case tc.mimeType == "":
				require.Empty(t, header.Get("Content-Type"), "expected no content type for a version without a MIME type")
				body = []byte{}
			default:
				require.Equal(t, tc.mimeType, header.Get("Content-Type"), "expected the content type of the document")
				body = tc.data
			}
			require.Equal(t, strconv.Itoa(len(body)), header.Get("Content-Length"), "expected the content length of the body that GET writes")

			if tc.method == http.MethodHead {
				require.Empty(t, w.Body.Bytes(), "expected HEAD to write no body")
				return
			}
			require.Equal(t, string(body), w.Body.String(), "expected the body to be the document or the lani frame of the object")

			// A lani frame holds the whole stored object, metadata and document.
			if tc.lani {
				payload, _, err := lani.ReadFrame(w.Body)
				require.NoError(t, err, "could not read the lani frame")

				decoded, err := object.Object(payload).Metadata()
				require.NoError(t, err, "could not decode the metadata in the frame")
				require.Equal(t, meta.ObjectID, decoded.ObjectID, "expected the metadata of the object in the frame")

				data, err := object.Object(payload).Data()
				require.NoError(t, err, "could not decode the document in the frame")
				require.Equal(t, len(tc.data), len(data), "expected the document in the frame")
			}
		})
	}

	t.Run("Malformed", func(t *testing.T) {
		w := httptest.NewRecorder()
		err := writeObject(w, httptest.NewRequest(http.MethodGet, "/", nil), http.StatusOK, object.Object{0xff})
		require.Error(t, err, "expected an object that cannot be decoded to return an error")
		require.Empty(t, w.Body.Bytes(), "expected no body for an object that cannot be decoded")
		require.Empty(t, w.Header().Get(headerETag), "expected no headers to be set, so that an error can still be rendered")
	})
}
