package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

// The ETag of a version is accepted back as an If-Match precondition for the version.
func TestIfMatchETag(t *testing.T) {
	for _, version := range []lamport.Scalar{{PID: 8, VID: 12}, {}, {PID: 4294967295, VID: 18446744073709551615}} {
		t.Run(version.String(), func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "/", nil)
			r.Header.Set(headerIfMatch, version.ETag())

			parsed, err := parseIfMatch(r)
			require.NoError(t, err, "expected the ETag to be a valid If-Match value")
			require.Equal(t, &version, parsed, "expected the ETag to round trip through If-Match")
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

//===========================================================================
// Object Route Tests
//===========================================================================

func TestObjectRoutes(t *testing.T) {
	srv, _ := newServer(t, func(conf *config.Config) { conf.MaxDocumentSize = 1 << 10 })
	serve(t, srv)

	ducks := &metadata.Collection{Name: "ducks"}
	require.NoError(t, testStore(t, srv).New(ducks), "could not create the ducks collection")

	objects := clctPath + "/ducks/obj"
	green := []byte(`{"color":"green"}`)
	jsonDoc := http.Header{"Content-Type": {"application/json"}}

	// Creates an object with the document and headers and returns its metadata.
	create := func(t *testing.T, data []byte, header http.Header) *metadata.Metadata {
		t.Helper()
		rep := doRequest(t, srv, http.MethodPost, objects, data, header)
		requireStatus(t, rep, http.StatusCreated)
		return decodeMetadata(t, rep)
	}

	// Returns the path of the object, or of a route below it.
	path := func(id ulid.ULID, parts ...string) string {
		return strings.Join(append([]string{objects, id.String()}, parts...), "/")
	}

	t.Run("Create", func(t *testing.T) {
		owner, group := ulid.MakeSecure(), ulid.MakeSecure()
		supplied := ulid.MakeSecure()

		tests := []struct {
			name   string
			data   []byte
			header http.Header
			check  func(t *testing.T, meta *metadata.Metadata)
		}{
			{name: "Document", data: green, header: jsonDoc, check: func(t *testing.T, meta *metadata.Metadata) {
				require.False(t, meta.ObjectID.IsZero(), "expected the store to assign an object ID")
				require.Equal(t, "application/json", meta.MIME, "expected the Content-Type to be stored as the MIME type")
			}},
			{name: "Metadata", data: green, header: http.Header{
				"Content-Type":   {"application/json; charset=UTF-8"},
				api.HeaderSchema: {"trisa.gds.VASP@1.2.0"},
				api.HeaderOwner:  {owner.String()},
				api.HeaderGroup:  {group.String()},
			}, check: func(t *testing.T, meta *metadata.Metadata) {
				require.Equal(t, "application/json; charset=UTF-8", meta.MIME, "expected the canonical media type with its parameters")
				require.Equal(t, &metadata.SchemaVersion{Name: "trisa.gds.VASP", Major: 1, Minor: 2}, meta.Schema, "expected the schema header to be stored")
				require.Equal(t, owner, meta.Owner, "expected the owner header to be stored")
				require.Equal(t, group, meta.Group, "expected the group header to be stored")
			}},
			{name: "SuppliedID", data: green, header: http.Header{"Content-Type": {"application/json"}, api.HeaderObjectID: {supplied.String()}}, check: func(t *testing.T, meta *metadata.Metadata) {
				require.Equal(t, supplied, meta.ObjectID, "expected the supplied object ID to be kept")
			}},
			{name: "EmptyDocument", data: []byte{}, header: http.Header{"Content-Type": {"application/octet-stream"}}, check: func(t *testing.T, meta *metadata.Metadata) {
				require.Equal(t, "application/octet-stream", meta.MIME, "expected an empty document to be stored")
			}},
			{name: "MaxSize", data: bytes.Repeat([]byte{'a'}, 1<<10), header: http.Header{"Content-Type": {"text/plain"}}, check: func(t *testing.T, meta *metadata.Metadata) {
				require.Equal(t, "text/plain", meta.MIME, "expected a document of exactly the maximum size to be stored")
			}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				rep := doRequest(t, srv, http.MethodPost, objects, tc.data, tc.header)
				requireStatus(t, rep, http.StatusCreated)

				meta := decodeMetadata(t, rep)
				require.Equal(t, lamport.Scalar{PID: 8, VID: 1}, meta.Version.Scalar, "expected the first version")
				require.Equal(t, ducks.ID, meta.CollectionID, "expected the object to be in the ducks collection")
				require.Equal(t, path(meta.ObjectID), rep.Header.Get("Location"), "expected the Location of the created object")
				require.Equal(t, `"8.1"`, rep.Header.Get(headerETag), "expected the ETag of the first version")
				require.Equal(t, meta.ObjectID.String(), rep.Header.Get(api.HeaderObjectID), "expected the object ID header")
				tc.check(t, meta)

				// The document is stored as it was sent.
				get := doRequest(t, srv, http.MethodGet, path(meta.ObjectID), nil, nil)
				requireStatus(t, get, http.StatusOK)
				require.Equal(t, string(tc.data), string(readBody(t, get)), "expected the document to be stored as it was sent")
			})
		}

		t.Run("Lani", func(t *testing.T) {
			rep := doRequest(t, srv, http.MethodPost, objects, green, http.Header{"Content-Type": {"application/json"}, "Accept": {"application/honu+lani"}})
			requireStatus(t, rep, http.StatusCreated)
			require.Equal(t, "application/honu+lani", rep.Header.Get("Content-Type"), "expected the metadata as lani")

			meta := &metadata.Metadata{}
			require.NoError(t, lani.Unmarshal(readBody(t, rep), meta), "could not decode the lani metadata")
			require.Equal(t, lamport.Scalar{PID: 8, VID: 1}, meta.Version.Scalar, "expected the metadata of the created version")
		})

		// Creating an object with the ID of a deleted or destroyed object recreates it as
		// the next version after its tombstone.
		t.Run("Recreate", func(t *testing.T) {
			for _, destroy := range []string{"false", "true"} {
				meta := create(t, green, jsonDoc)
				rep := doRequest(t, srv, http.MethodDelete, path(meta.ObjectID), nil, http.Header{api.HeaderDestroy: {destroy}})
				requireStatus(t, rep, http.StatusNoContent)

				header := http.Header{"Content-Type": {"application/json"}, api.HeaderObjectID: {meta.ObjectID.String()}}
				recreated := create(t, []byte(`{"color":"teal"}`), header)
				require.Equal(t, meta.ObjectID, recreated.ObjectID, "expected the object to be recreated with its ID")
				require.Equal(t, lamport.Scalar{PID: 8, VID: 3}, recreated.Version.Scalar, "expected the version after the tombstone (destroy=%s)", destroy)
			}
		})

		t.Run("Failed", func(t *testing.T) {
			live := create(t, green, jsonDoc)
			tests := []struct {
				name   string
				path   string
				data   []byte
				header http.Header
				err    error
			}{
				{name: "MissingContentType", path: objects, data: green, header: http.Header{}, err: errors.ErrMissingContentType},
				{name: "InvalidContentType", path: objects, data: green, header: http.Header{"Content-Type": {"application/"}}, err: errors.ErrInvalidContentType},
				{name: "InvalidObjectID", path: objects, data: green, header: http.Header{"Content-Type": {"application/json"}, api.HeaderObjectID: {"duck"}}, err: errors.ErrInvalidObjectID},
				{name: "InvalidSchema", path: objects, data: green, header: http.Header{"Content-Type": {"application/json"}, api.HeaderSchema: {"vasp@1.2"}}, err: errors.ErrInvalidSchema},
				{name: "InvalidOwner", path: objects, data: green, header: http.Header{"Content-Type": {"application/json"}, api.HeaderOwner: {"owner"}}, err: errors.ErrInvalidOwner},
				{name: "InvalidGroup", path: objects, data: green, header: http.Header{"Content-Type": {"application/json"}, api.HeaderGroup: {"group"}}, err: errors.ErrInvalidGroup},
				{name: "TooLarge", path: objects, data: bytes.Repeat([]byte{'a'}, 1<<10+1), header: http.Header{"Content-Type": {"text/plain"}}, err: errors.ErrDocumentTooLarge},
				{name: "NoCollection", path: clctPath + "/geese/obj", data: green, header: jsonDoc, err: errors.ErrNoCollection},
				{name: "AlreadyExists", path: objects, data: green, header: http.Header{"Content-Type": {"application/json"}, api.HeaderObjectID: {live.ObjectID.String()}}, err: errors.ErrAlreadyExists},
			}

			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					rep := doRequest(t, srv, http.MethodPost, tc.path, tc.data, tc.header)
					requireError(t, rep, tc.err)
				})
			}

			// A body without a Content-Length (the client cannot know the length of the
			// reader, so it sends the body chunked) is limited as it is read.
			t.Run("TooLargeChunked", func(t *testing.T) {
				body := io.MultiReader(bytes.NewReader(bytes.Repeat([]byte{'a'}, 1<<10)), strings.NewReader("a"))
				req, err := http.NewRequest(http.MethodPost, srv.URL()+objects, body)
				require.NoError(t, err, "could not create the request")
				req.Header.Set("Content-Type", "text/plain")
				authorize(t, srv, req)

				rep, err := http.DefaultClient.Do(req)
				require.NoError(t, err, "could not send the request")
				defer rep.Body.Close()
				requireError(t, rep, errors.ErrDocumentTooLarge)
			})
		})
	})

	t.Run("Retrieve", func(t *testing.T) {
		live := create(t, green, jsonDoc)
		empty := create(t, []byte{}, http.Header{"Content-Type": {"application/octet-stream"}})

		deleted := create(t, green, jsonDoc)
		requireStatus(t, doRequest(t, srv, http.MethodDelete, path(deleted.ObjectID), nil, nil), http.StatusNoContent)

		destroyed := create(t, green, jsonDoc)
		requireStatus(t, doRequest(t, srv, http.MethodDelete, path(destroyed.ObjectID), nil, http.Header{api.HeaderDestroy: {"true"}}), http.StatusNoContent)

		// An object round trips as raw bytes and as a lani frame, with and without a
		// document, and HEAD has the same headers as GET without the body.
		t.Run("RoundTrip", func(t *testing.T) {
			tests := []struct {
				name string
				meta *metadata.Metadata
				data []byte
			}{
				{name: "Document", meta: live, data: green},
				{name: "EmptyDocument", meta: empty, data: []byte{}},
			}

			for _, tc := range tests {
				for _, accept := range []string{"", "application/honu+lani"} {
					t.Run(tc.name+"/"+cmpOr(accept, "raw"), func(t *testing.T) {
						header := http.Header{}
						if accept != "" {
							header.Set("Accept", accept)
						}

						get := doRequest(t, srv, http.MethodGet, path(tc.meta.ObjectID), nil, header)
						requireStatus(t, get, http.StatusOK)
						body := readBody(t, get)
						require.Equal(t, `"8.1"`, get.Header.Get(headerETag), "expected the ETag of the latest version")
						require.Equal(t, strconv.Itoa(len(body)), get.Header.Get("Content-Length"), "expected the length of the body")

						if accept == "" {
							require.Equal(t, tc.meta.MIME, get.Header.Get("Content-Type"), "expected the content type of the document")
							require.Equal(t, string(tc.data), string(body), "expected the document as it was stored")
						} else {
							require.Equal(t, "application/honu+lani", get.Header.Get("Content-Type"), "expected the lani content type")
							payload, _, err := lani.ReadFrame(bytes.NewReader(body))
							require.NoError(t, err, "could not read the lani frame")

							meta, err := object.Object(payload).Metadata()
							require.NoError(t, err, "could not decode the metadata in the frame")
							require.Equal(t, tc.meta.ObjectID, meta.ObjectID, "expected the metadata of the object in the frame")

							data, err := object.Object(payload).Data()
							require.NoError(t, err, "could not decode the document in the frame")
							require.Equal(t, string(tc.data), string(data), "expected the document in the frame")
						}

						head := doRequest(t, srv, http.MethodHead, path(tc.meta.ObjectID), nil, header)
						requireStatus(t, head, http.StatusOK)
						require.Empty(t, readBody(t, head), "expected HEAD to return no body")
						requireSameHeaders(t, get, head)
					})
				}
			}
		})

		// HEAD and GET tell a live, a deleted, a destroyed, and a never stored object
		// apart, and the reply for a deleted object carries the tombstone's headers.
		t.Run("Status", func(t *testing.T) {
			tests := []struct {
				name string
				id   ulid.ULID
				code int
				etag string
			}{
				{name: "Live", id: live.ObjectID, code: http.StatusOK, etag: `"8.1"`},
				{name: "Deleted", id: deleted.ObjectID, code: http.StatusGone, etag: `"8.2"`},
				{name: "Destroyed", id: destroyed.ObjectID, code: http.StatusGone, etag: `"8.2"`},
				{name: "NeverStored", id: ulid.MakeSecure(), code: http.StatusNotFound, etag: ""},
			}

			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					get := doRequest(t, srv, http.MethodGet, path(tc.id), nil, nil)
					head := doRequest(t, srv, http.MethodHead, path(tc.id), nil, nil)
					require.Equal(t, tc.code, get.StatusCode, "expected the status of GET")
					require.Equal(t, tc.code, head.StatusCode, "expected HEAD to have the status of GET")
					require.Equal(t, tc.etag, get.Header.Get(headerETag), "expected the ETag of the latest version, including a tombstone")
					require.Empty(t, readBody(t, head), "expected HEAD to return no body")
					requireSameHeaders(t, get, head)
				})
			}
		})

		// A client that holds the latest version receives 304 for the document and the
		// metadata, in either content type; a deleted or never stored object replies
		// with its error whatever If-None-Match says.
		t.Run("Conditional", func(t *testing.T) {
			for _, route := range []string{path(live.ObjectID), path(live.ObjectID, "meta")} {
				for _, accept := range []string{"", "application/honu+lani"} {
					header := http.Header{headerIfNoneMatch: {`"8.1"`}}
					if accept != "" {
						header.Set("Accept", accept)
					}

					for _, method := range []string{http.MethodGet, http.MethodHead} {
						rep := doRequest(t, srv, method, route, nil, header)
						requireNotModified(t, rep, `"8.1"`)
						require.Equal(t, live.ObjectID.String(), rep.Header.Get(api.HeaderObjectID), "expected the 304 reply to %s %s to describe the object", method, route)
					}

					header.Set(headerIfNoneMatch, `"8.0"`)
					rep := doRequest(t, srv, http.MethodGet, route, nil, header)
					requireStatus(t, rep, http.StatusOK)
					require.NotEmpty(t, readBody(t, rep), "expected a stale ETag to receive the full reply from %s", route)
				}
			}

			for _, id := range []ulid.ULID{deleted.ObjectID, destroyed.ObjectID} {
				for _, value := range []string{"*", `"8.2"`} {
					requireError(t, doRequest(t, srv, http.MethodGet, path(id), nil, http.Header{headerIfNoneMatch: {value}}), errors.ErrDeleted)
					requireError(t, doRequest(t, srv, http.MethodGet, path(id, "meta"), nil, http.Header{headerIfNoneMatch: {value}}), errors.ErrDeleted)
				}
			}

			requireError(t, doRequest(t, srv, http.MethodGet, path(ulid.MakeSecure()), nil, http.Header{headerIfNoneMatch: {"*"}}), errors.ErrNotFound)
		})

		t.Run("Failed", func(t *testing.T) {
			requireError(t, doRequest(t, srv, http.MethodGet, objects+"/duck", nil, nil), errors.ErrInvalidObjectID)
			requireError(t, doRequest(t, srv, http.MethodGet, clctPath+"/geese/obj/"+live.ObjectID.String(), nil, nil), errors.ErrNoCollection)
		})
	})

	t.Run("Metadata", func(t *testing.T) {
		live := create(t, green, http.Header{"Content-Type": {"application/json"}, api.HeaderSchema: {"vasp@1.0.0"}})
		deleted := create(t, green, jsonDoc)
		requireStatus(t, doRequest(t, srv, http.MethodDelete, path(deleted.ObjectID), nil, nil), http.StatusNoContent)

		t.Run("JSON", func(t *testing.T) {
			rep := doRequest(t, srv, http.MethodGet, path(live.ObjectID, "meta"), nil, nil)
			requireStatus(t, rep, http.StatusOK)
			require.Equal(t, mime.JSON.ContentType(), rep.Header.Get("Content-Type"), "expected the metadata as JSON by default")
			require.Equal(t, `"8.1"`, rep.Header.Get(headerETag), "expected the object headers with the metadata")
			require.Equal(t, "vasp@1.0.0", rep.Header.Get(api.HeaderSchema), "expected the schema header")
			requireSameMetadata(t, live, decodeMetadata(t, rep))
		})

		t.Run("Lani", func(t *testing.T) {
			rep := doRequest(t, srv, http.MethodGet, path(live.ObjectID, "meta"), nil, http.Header{"Accept": {"application/honu+lani"}})
			requireStatus(t, rep, http.StatusOK)
			require.Equal(t, "application/honu+lani", rep.Header.Get("Content-Type"), "expected the metadata as lani")

			meta := &metadata.Metadata{}
			require.NoError(t, lani.Unmarshal(readBody(t, rep), meta), "could not decode the lani metadata")
			requireSameMetadata(t, live, meta)
		})

		t.Run("Failed", func(t *testing.T) {
			rep := doRequest(t, srv, http.MethodGet, path(deleted.ObjectID, "meta"), nil, nil)
			requireError(t, rep, errors.ErrDeleted)
			require.Equal(t, `"8.2"`, rep.Header.Get(headerETag), "expected the headers of the tombstone")

			requireError(t, doRequest(t, srv, http.MethodGet, path(ulid.MakeSecure(), "meta"), nil, nil), errors.ErrNotFound)
		})
	})

	t.Run("Update", func(t *testing.T) {
		owner, group := ulid.MakeSecure(), ulid.MakeSecure()

		t.Run("Updated", func(t *testing.T) {
			tests := []struct {
				name    string
				ifMatch string
			}{
				{name: "Unconditional", ifMatch: ""},
				{name: "IfMatch", ifMatch: `"8.1"`},
				{name: "IfMatchAny", ifMatch: "*"},
			}

			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					meta := create(t, green, http.Header{"Content-Type": {"application/json"}, api.HeaderOwner: {owner.String()}, api.HeaderSchema: {"vasp@1.0.0"}})

					header := http.Header{"Content-Type": {"text/plain"}, api.HeaderSchema: {"vasp@2.0.0"}, api.HeaderGroup: {group.String()}}
					if tc.ifMatch != "" {
						header.Set(headerIfMatch, tc.ifMatch)
					}

					rep := doRequest(t, srv, http.MethodPut, path(meta.ObjectID), []byte("teal"), header)
					requireStatus(t, rep, http.StatusOK)

					updated := decodeMetadata(t, rep)
					require.Equal(t, lamport.Scalar{PID: 8, VID: 2}, updated.Version.Scalar, "expected the next version")
					require.Equal(t, `"8.2"`, rep.Header.Get(headerETag), "expected the ETag of the new version")
					require.Equal(t, "text/plain", updated.MIME, "expected the Content-Type to replace the MIME type")
					require.Equal(t, &metadata.SchemaVersion{Name: "vasp", Major: 2}, updated.Schema, "expected the schema header to replace the schema")
					require.Equal(t, group, updated.Group, "expected the group header to set the group")
					require.Equal(t, owner, updated.Owner, "expected the owner to be kept when its header is not sent")
					require.True(t, updated.Created.Equal(meta.Created), "expected the creation time to be kept")

					get := doRequest(t, srv, http.MethodGet, path(meta.ObjectID), nil, nil)
					requireStatus(t, get, http.StatusOK)
					require.Equal(t, "teal", string(readBody(t, get)), "expected the new document")
				})
			}
		})

		t.Run("Failed", func(t *testing.T) {
			live := create(t, green, jsonDoc)
			deleted := create(t, green, jsonDoc)
			requireStatus(t, doRequest(t, srv, http.MethodDelete, path(deleted.ObjectID), nil, nil), http.StatusNoContent)

			tests := []struct {
				name   string
				path   string
				header http.Header
				err    error
			}{
				{name: "StaleVersion", path: path(live.ObjectID), header: http.Header{"Content-Type": {"text/plain"}, headerIfMatch: {`"8.0"`}}, err: errors.ErrVersionConflict},
				{name: "OtherPID", path: path(live.ObjectID), header: http.Header{"Content-Type": {"text/plain"}, headerIfMatch: {`"9.1"`}}, err: errors.ErrVersionConflict},
				{name: "WeakETag", path: path(live.ObjectID), header: http.Header{"Content-Type": {"text/plain"}, headerIfMatch: {`W/"8.1"`}}, err: errors.ErrInvalidETag},
				{name: "MissingContentType", path: path(live.ObjectID), header: http.Header{}, err: errors.ErrMissingContentType},
				{name: "Deleted", path: path(deleted.ObjectID), header: http.Header{"Content-Type": {"text/plain"}}, err: errors.ErrDeleted},
				{name: "NeverStored", path: path(ulid.MakeSecure()), header: http.Header{"Content-Type": {"text/plain"}}, err: errors.ErrNotFound},
				{name: "InvalidObjectID", path: objects + "/duck", header: http.Header{"Content-Type": {"text/plain"}}, err: errors.ErrInvalidObjectID},
			}

			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					requireError(t, doRequest(t, srv, http.MethodPut, tc.path, []byte("teal"), tc.header), tc.err)
				})
			}

			// The failed updates did not write a version.
			get := doRequest(t, srv, http.MethodGet, path(live.ObjectID), nil, nil)
			requireStatus(t, get, http.StatusOK)
			require.Equal(t, `"8.1"`, get.Header.Get(headerETag), "expected the failed updates not to write a version")
		})
	})

	t.Run("Delete", func(t *testing.T) {
		tests := []struct {
			name    string
			destroy []string // the Honu-Destroy header; nil for no header
			repeat  error    // the error of the same request a second time
		}{
			{name: "Delete", destroy: nil, repeat: errors.ErrNotFound},
			{name: "DeleteFalse", destroy: []string{"false"}, repeat: errors.ErrNotFound},
			{name: "Destroy", destroy: []string{"true"}, repeat: errors.ErrNotFound},
			{name: "DestroyUpperCase", destroy: []string{"TRUE"}, repeat: errors.ErrNotFound},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				meta := create(t, green, jsonDoc)
				header := http.Header{api.HeaderDestroy: tc.destroy}

				rep := doRequest(t, srv, http.MethodDelete, path(meta.ObjectID), nil, header)
				requireStatus(t, rep, http.StatusNoContent)
				require.Empty(t, readBody(t, rep), "expected no body")

				get := doRequest(t, srv, http.MethodGet, path(meta.ObjectID), nil, nil)
				requireError(t, get, errors.ErrDeleted)

				requireError(t, doRequest(t, srv, http.MethodDelete, path(meta.ObjectID), nil, header), tc.repeat)
			})
		}

		t.Run("DestroyDeleted", func(t *testing.T) {
			meta := create(t, green, jsonDoc)
			requireStatus(t, doRequest(t, srv, http.MethodDelete, path(meta.ObjectID), nil, nil), http.StatusNoContent)
			requireStatus(t, doRequest(t, srv, http.MethodDelete, path(meta.ObjectID), nil, http.Header{api.HeaderDestroy: {"true"}}), http.StatusNoContent)
		})

		t.Run("Failed", func(t *testing.T) {
			live := create(t, green, jsonDoc)
			requireError(t, doRequest(t, srv, http.MethodDelete, path(live.ObjectID), nil, http.Header{api.HeaderDestroy: {"yes"}}), errors.ErrInvalidDestroy)
			requireError(t, doRequest(t, srv, http.MethodDelete, path(ulid.MakeSecure()), nil, nil), errors.ErrNotFound)
			requireError(t, doRequest(t, srv, http.MethodDelete, path(ulid.MakeSecure()), nil, http.Header{api.HeaderDestroy: {"true"}}), errors.ErrNotFound)
			requireError(t, doRequest(t, srv, http.MethodDelete, objects+"/duck", nil, nil), errors.ErrInvalidObjectID)

			// The rejected destroy did not delete the object.
			requireStatus(t, doRequest(t, srv, http.MethodGet, path(live.ObjectID), nil, nil), http.StatusOK)
		})
	})

	t.Run("Versions", func(t *testing.T) {
		// An object with a version 8.1 (green), 8.2 (teal), and a tombstone 8.3.
		meta := create(t, green, jsonDoc)
		requireStatus(t, doRequest(t, srv, http.MethodPut, path(meta.ObjectID), []byte("teal"), http.Header{"Content-Type": {"text/plain"}}), http.StatusOK)
		requireStatus(t, doRequest(t, srv, http.MethodDelete, path(meta.ObjectID), nil, nil), http.StatusNoContent)

		t.Run("Retrieve", func(t *testing.T) {
			tests := []struct {
				version string
				mime    string
				data    string
			}{
				{version: "8.1", mime: "application/json", data: string(green)},
				{version: "8.2", mime: "text/plain", data: "teal"},
				{version: "8.3", mime: "", data: ""},
			}

			for _, tc := range tests {
				t.Run(tc.version, func(t *testing.T) {
					get := doRequest(t, srv, http.MethodGet, path(meta.ObjectID, "ver", tc.version), nil, nil)
					requireStatus(t, get, http.StatusOK)
					require.Equal(t, strconv.Quote(tc.version), get.Header.Get(headerETag), "expected the ETag of the requested version")
					require.Equal(t, tc.data, string(readBody(t, get)), "expected the document of the requested version")
					if tc.mime != "" {
						require.Equal(t, tc.mime, get.Header.Get("Content-Type"), "expected the content type of the requested version")
					}

					head := doRequest(t, srv, http.MethodHead, path(meta.ObjectID, "ver", tc.version), nil, nil)
					requireStatus(t, head, http.StatusOK)
					require.Empty(t, readBody(t, head), "expected HEAD to return no body")
					requireSameHeaders(t, get, head)

					rep := doRequest(t, srv, http.MethodGet, path(meta.ObjectID, "ver", tc.version, "meta"), nil, nil)
					requireStatus(t, rep, http.StatusOK)
					require.Equal(t, strconv.Quote(tc.version), rep.Header.Get(headerETag), "expected the ETag of the requested version")
					version := decodeMetadata(t, rep)
					require.Equal(t, tc.version, version.Version.Scalar.String(), "expected the metadata of the requested version")
					require.Equal(t, tc.mime, version.MIME, "expected the MIME type of the requested version")
				})
			}

			t.Run("Failed", func(t *testing.T) {
				tests := []struct {
					name string
					path string
					err  error
				}{
					{name: "VersionNotFound", path: path(meta.ObjectID, "ver", "8.4"), err: errors.ErrVersionNotFound},
					{name: "OtherPID", path: path(meta.ObjectID, "ver", "9.1"), err: errors.ErrVersionNotFound},
					{name: "NeverStored", path: path(ulid.MakeSecure(), "ver", "8.1"), err: errors.ErrNotFound},
					{name: "InvalidVersion", path: path(meta.ObjectID, "ver", "8"), err: errors.ErrInvalidVersion},
					{name: "InvalidObjectID", path: objects + "/duck/ver/8.1", err: errors.ErrInvalidObjectID},
					{name: "MetadataVersionNotFound", path: path(meta.ObjectID, "ver", "8.4", "meta"), err: errors.ErrVersionNotFound},
					{name: "MetadataInvalidVersion", path: path(meta.ObjectID, "ver", "eight", "meta"), err: errors.ErrInvalidVersion},
				}

				for _, tc := range tests {
					t.Run(tc.name, func(t *testing.T) {
						rep := doRequest(t, srv, http.MethodGet, tc.path, nil, nil)
						requireError(t, rep, tc.err)
						require.Empty(t, rep.Header.Get(headerETag), "expected no object headers on a failed version request")
					})
				}
			})
		})

		// Each version, its tombstone included, replies 304 to its own ETag and in full
		// to the ETag of another version.
		t.Run("Conditional", func(t *testing.T) {
			for _, version := range []string{"8.1", "8.2", "8.3"} {
				etag := strconv.Quote(version)
				for _, route := range []string{path(meta.ObjectID, "ver", version), path(meta.ObjectID, "ver", version, "meta")} {
					for _, method := range []string{http.MethodGet, http.MethodHead} {
						requireNotModified(t, doRequest(t, srv, method, route, nil, http.Header{headerIfNoneMatch: {etag}}), etag)
					}

					rep := doRequest(t, srv, http.MethodGet, route, nil, http.Header{headerIfNoneMatch: {`"8.9"`}})
					requireStatus(t, rep, http.StatusOK)
					require.Equal(t, etag, rep.Header.Get(headerETag), "expected the full reply from %s to carry the ETag of the version", route)
				}
			}

			// The latest version is the tombstone, so the latest-version routes reply
			// 410 even to its ETag, and a version not in the history replies 404.
			requireError(t, doRequest(t, srv, http.MethodGet, path(meta.ObjectID), nil, http.Header{headerIfNoneMatch: {`"8.3"`}}), errors.ErrDeleted)
			requireError(t, doRequest(t, srv, http.MethodGet, path(meta.ObjectID, "meta"), nil, http.Header{headerIfNoneMatch: {"*"}}), errors.ErrDeleted)
			requireError(t, doRequest(t, srv, http.MethodGet, path(meta.ObjectID, "ver", "8.4"), nil, http.Header{headerIfNoneMatch: {"*"}}), errors.ErrVersionNotFound)
			requireError(t, doRequest(t, srv, http.MethodGet, path(meta.ObjectID, "ver", "8.4", "meta"), nil, http.Header{headerIfNoneMatch: {"*"}}), errors.ErrVersionNotFound)
		})

		t.Run("Restore", func(t *testing.T) {
			restore := func(t *testing.T, id ulid.ULID, version string) *http.Response {
				t.Helper()
				body, err := json.Marshal(&api.RestoreRequest{Version: version})
				require.NoError(t, err, "could not encode the restore request")
				return doRequest(t, srv, http.MethodPost, path(id, "ver"), body, jsonDoc)
			}

			// Restoring a version of a deleted object brings it back as a new version.
			t.Run("Deleted", func(t *testing.T) {
				rep := restore(t, meta.ObjectID, "8.1")
				requireStatus(t, rep, http.StatusCreated)

				restored := decodeMetadata(t, rep)
				require.Equal(t, lamport.Scalar{PID: 8, VID: 4}, restored.Version.Scalar, "expected the version after the tombstone")
				require.Equal(t, "application/json", restored.MIME, "expected the MIME type of the restored version")
				require.Equal(t, path(meta.ObjectID, "ver", "8.4"), rep.Header.Get("Location"), "expected the Location of the new version")
				require.Equal(t, `"8.4"`, rep.Header.Get(headerETag), "expected the ETag of the new version")

				get := doRequest(t, srv, http.MethodGet, path(meta.ObjectID), nil, nil)
				requireStatus(t, get, http.StatusOK)
				require.Equal(t, string(green), string(readBody(t, get)), "expected the document of the restored version")
			})

			// Restoring the latest version writes nothing.
			t.Run("Latest", func(t *testing.T) {
				rep := restore(t, meta.ObjectID, "8.4")
				requireStatus(t, rep, http.StatusOK)
				require.Empty(t, rep.Header.Get("Location"), "expected no Location when nothing is written")
				require.Equal(t, lamport.Scalar{PID: 8, VID: 4}, decodeMetadata(t, rep).Version.Scalar, "expected the latest version")
			})

			t.Run("Live", func(t *testing.T) {
				rep := restore(t, meta.ObjectID, "8.2")
				requireStatus(t, rep, http.StatusCreated)
				require.Equal(t, lamport.Scalar{PID: 8, VID: 5}, decodeMetadata(t, rep).Version.Scalar, "expected the next version")

				get := doRequest(t, srv, http.MethodGet, path(meta.ObjectID), nil, nil)
				requireStatus(t, get, http.StatusOK)
				require.Equal(t, "teal", string(readBody(t, get)), "expected the document of the restored version")
			})

			t.Run("Failed", func(t *testing.T) {
				tests := []struct {
					name    string
					id      ulid.ULID
					version string
					err     error
				}{
					{name: "Tombstone", id: meta.ObjectID, version: "8.3", err: errors.ErrRestoreTombstone},
					{name: "VersionNotFound", id: meta.ObjectID, version: "8.9", err: errors.ErrVersionNotFound},
					{name: "NeverStored", id: ulid.MakeSecure(), version: "8.1", err: errors.ErrNotFound},
					{name: "InvalidVersion", id: meta.ObjectID, version: "8", err: errors.ValidationError(nil, errors.InvalidField("version", errors.ErrInvalidVersion))},
					{name: "MissingVersion", id: meta.ObjectID, version: "", err: errors.ValidationError(nil, errors.MissingField("version"))},
				}

				for _, tc := range tests {
					t.Run(tc.name, func(t *testing.T) {
						requireError(t, restore(t, tc.id, tc.version), tc.err)
					})
				}

				requireError(t, doRequest(t, srv, http.MethodPost, objects+"/duck/ver", []byte(`{"version":"8.1"}`), jsonDoc), errors.ErrInvalidObjectID)

				// The failed restores did not write a version.
				get := doRequest(t, srv, http.MethodGet, path(meta.ObjectID), nil, nil)
				requireStatus(t, get, http.StatusOK)
				require.Equal(t, `"8.5"`, get.Header.Get(headerETag), "expected the failed restores not to write a version")
			})
		})
	})
}

// Sends a request to the server with the body and headers. The body of the response
// is closed when the test ends.
func doRequest(t *testing.T, srv *Server, method, path string, body []byte, header http.Header) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL()+path, bytes.NewReader(body))
	require.NoError(t, err, "could not create the request")

	for key, values := range header {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	authorize(t, srv, req)
	rep, err := http.DefaultClient.Do(req)
	require.NoError(t, err, "could not send the request")
	t.Cleanup(func() { rep.Body.Close() })
	return rep
}

// Returns the body of the response.
func readBody(t *testing.T, rep *http.Response) []byte {
	t.Helper()
	body, err := io.ReadAll(rep.Body)
	require.NoError(t, err, "could not read the response body")
	return body
}

// Decodes the JSON metadata in the body of the response.
func decodeMetadata(t *testing.T, rep *http.Response) *metadata.Metadata {
	t.Helper()
	meta := &metadata.Metadata{}
	require.NoError(t, json.Unmarshal(readBody(t, rep), meta), "could not decode the metadata")
	return meta
}

// Requires the status code, and shows the error in the reply if it is an error.
func requireStatus(t *testing.T, rep *http.Response, code int) {
	t.Helper()
	if rep.StatusCode != code && rep.StatusCode >= 400 {
		reply := &api.Reply{}
		json.Unmarshal(readBody(t, rep), reply)
		require.Equal(t, code, rep.StatusCode, "unexpected status code with error %q", reply.Error)
	}
	require.Equal(t, code, rep.StatusCode, "unexpected status code")
}

// Requires that the response is the JSON reply of the status error, including the
// error details of any invalid fields.
func requireError(t *testing.T, rep *http.Response, err error) {
	t.Helper()
	expected := &errors.StatusError{}
	require.True(t, errors.As(err, &expected), "expected %v to be a status error", err)
	require.Equal(t, expected.Code, rep.StatusCode, "expected the status code of %v", err)

	reply := &api.Reply{}
	require.NoError(t, json.Unmarshal(readBody(t, rep), reply), "could not decode the error reply")
	require.Equal(t, expected.Message, reply.Error, "expected the error message of %v", err)
	require.Equal(t, render.Reply(expected).ErrorDetail, reply.ErrorDetail, "expected the invalid fields of %v in the error details", err)
}

// Requires that a HEAD response has the headers of the GET response, except for those
// that are set per response.
func requireSameHeaders(t *testing.T, get, head *http.Response) {
	t.Helper()
	for _, key := range []string{headerETag, headerLastModified, "Content-Type", "Content-Length", api.HeaderObjectID, api.HeaderCreated, api.HeaderSchema, api.HeaderOwner, api.HeaderGroup} {
		require.Equal(t, get.Header.Values(key), head.Header.Values(key), "expected HEAD to have the %s header of GET", key)
	}
}

// Requires that the metadata describes the same object version.
func requireSameMetadata(t *testing.T, expected, actual *metadata.Metadata) {
	t.Helper()
	require.Equal(t, expected.ObjectID, actual.ObjectID, "expected the metadata of the object")
	require.Equal(t, expected.Version.Scalar, actual.Version.Scalar, "expected the metadata of the version")
	require.Equal(t, expected.MIME, actual.MIME, "expected the MIME type of the version")
	require.Equal(t, expected.Schema, actual.Schema, "expected the schema of the version")
}

// Returns s, or the fallback if s is empty.
func cmpOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
