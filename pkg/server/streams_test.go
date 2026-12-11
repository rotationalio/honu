package server

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

func TestParseListOptions(t *testing.T) {
	start := ulid.MakeSecure()

	tests := []struct {
		name       string
		query      string
		start      ulid.ULID
		tombstones bool
		destroyed  bool
		err        error
	}{
		{name: "Default", query: ""},
		{name: "Start", query: "start=" + start.String(), start: start},
		{name: "Tombstones", query: "tombstones=true", tombstones: true},
		{name: "Destroyed", query: "destroyed=1", destroyed: true},
		{name: "Both", query: "tombstones=true&destroyed=TRUE", tombstones: true, destroyed: true},
		{name: "False", query: "tombstones=false&destroyed=0"},
		{name: "InvalidStart", query: "start=duck", err: errors.ErrInvalidObjectID},
		{name: "ZeroStart", query: "start=" + ulid.Zero.String(), err: errors.ErrInvalidObjectID},
		{name: "InvalidTombstones", query: "tombstones=yes", err: errors.ErrInvalidListFlag},
		{name: "InvalidDestroyed", query: "destroyed=maybe", err: errors.ErrInvalidListFlag},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := http.NewRequest(http.MethodGet, "/v1/collections/ducks/objects?"+tc.query, nil)
			require.NoError(t, err, "could not create the request")

			opts, err := parseListOptions(r)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected the query to be rejected")
				require.Nil(t, opts, "expected no options with an error")
				return
			}

			require.NoError(t, err, "expected the query to be parsed")
			require.Equal(t, tc.start, opts.Start, "expected the start of the list")
			require.Equal(t, tc.tombstones, opts.IncludeTombstones, "expected the tombstones flag")
			require.Equal(t, tc.destroyed, opts.IncludeDestroyed, "expected the destroyed flag")
		})
	}
}

func TestStreamRoutes(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)

	geese := &metadata.Collection{Name: "geese"}
	require.NoError(t, srv.db.New(geese), "could not create the geese collection")

	empty := &metadata.Collection{Name: "swans"}
	require.NoError(t, srv.db.New(empty), "could not create the swans collection")

	objects := "/v1/collections/geese/objects"
	jsonDoc := http.Header{"Content-Type": {"application/json"}}

	// Five objects in ID order: a, b, and c are live (b has two versions), d is deleted,
	// and e is destroyed.
	ids := make([]ulid.ULID, 5)
	for i := range ids {
		ids[i] = ulid.MakeSecure()
	}
	slices.SortFunc(ids, func(a, b ulid.ULID) int { return a.Compare(b) })
	a, b, c, d, e := ids[0], ids[1], ids[2], ids[3], ids[4]

	for i, id := range ids {
		header := http.Header{"Content-Type": {"application/json"}, api.HeaderObjectID: {id.String()}}
		rep := doRequest(t, srv, http.MethodPost, objects, []byte(`{"goose":`+strconv.Itoa(i)+`}`), header)
		requireStatus(t, rep, http.StatusCreated)
	}

	requireStatus(t, doRequest(t, srv, http.MethodPut, objects+"/"+b.String(), []byte(`{"goose":"b"}`), jsonDoc), http.StatusOK)
	requireStatus(t, doRequest(t, srv, http.MethodDelete, objects+"/"+d.String(), nil, nil), http.StatusNoContent)
	requireStatus(t, doRequest(t, srv, http.MethodDelete, objects+"/"+e.String(), nil, http.Header{api.HeaderDestroy: {"true"}}), http.StatusNoContent)

	// The Accept headers of the two stream formats, and the content type of each reply.
	formats := []struct {
		name        string
		accept      []string
		contentType string
	}{
		{name: "Lani", accept: []string{"application/honu+lani"}, contentType: laniContentType},
		{name: "JSON", accept: []string{"application/json"}, contentType: mime.JSON.ContentType()},
		{name: "NoAccept", accept: nil, contentType: mime.JSON.ContentType()},
		{name: "Any", accept: []string{"*/*"}, contentType: mime.JSON.ContentType()},
		{name: "FirstStreamable", accept: []string{"application/msgpack, application/honu+lani"}, contentType: laniContentType},
	}

	t.Run("List", func(t *testing.T) {
		tests := []struct {
			name     string
			query    string
			expected []ulid.ULID
		}{
			{name: "Live", query: "", expected: []ulid.ULID{a, b, c}},
			{name: "Tombstones", query: "?tombstones=true", expected: []ulid.ULID{a, b, c, d}},
			{name: "Destroyed", query: "?destroyed=true", expected: []ulid.ULID{a, b, c, d, e}},
			{name: "Start", query: "?start=" + b.String(), expected: []ulid.ULID{b, c}},
			{name: "StartDestroyed", query: "?destroyed=true&start=" + d.String(), expected: []ulid.ULID{d, e}},
			{name: "StartAfterLast", query: "?start=" + ulid.MustNew(ulid.MaxTime(), nil).String(), expected: nil},
		}

		for _, tc := range tests {
			for _, format := range formats {
				t.Run(tc.name+"/"+format.name, func(t *testing.T) {
					rep := doRequest(t, srv, http.MethodGet, objects+tc.query, nil, http.Header{"Accept": format.accept})
					requireStatus(t, rep, http.StatusOK)
					require.Equal(t, format.contentType, rep.Header.Get("Content-Type"), "expected the content type of the stream format")

					stream := readStream(t, rep)
					require.Equal(t, tc.expected, stream.ids(), "expected the latest version of each listed object in ID order")
					require.Equal(t, &api.StreamStatus{Code: http.StatusOK, Count: uint64(len(tc.expected))}, stream.status, "expected a complete stream")
				})
			}
		}

		// The latest version of each object is listed with its document.
		t.Run("Latest", func(t *testing.T) {
			for _, format := range formats[:2] {
				rep := doRequest(t, srv, http.MethodGet, objects, nil, http.Header{"Accept": format.accept})
				requireStatus(t, rep, http.StatusOK)

				stream := readStream(t, rep)
				require.Len(t, stream.objects, 3, "expected the live objects (%s)", format.name)
				require.Equal(t, "8.2", stream.objects[1].Version.Scalar.String(), "expected the latest version of b (%s)", format.name)
				require.Equal(t, `{"goose":"b"}`, string(stream.data[1]), "expected the document of the latest version of b (%s)", format.name)
				require.Equal(t, `{"goose":0}`, string(stream.data[0]), "expected the document of a (%s)", format.name)
			}
		})

		t.Run("EmptyCollection", func(t *testing.T) {
			rep := doRequest(t, srv, http.MethodGet, "/v1/collections/swans/objects", nil, nil)
			requireStatus(t, rep, http.StatusOK)

			stream := readStream(t, rep)
			require.Empty(t, stream.objects, "expected no objects")
			require.Equal(t, &api.StreamStatus{Code: http.StatusOK}, stream.status, "expected a complete stream with no objects")
		})

		t.Run("Head", func(t *testing.T) {
			rep := doRequest(t, srv, http.MethodHead, objects, nil, http.Header{"Accept": {"application/honu+lani"}})
			requireStatus(t, rep, http.StatusOK)
			require.Equal(t, laniContentType, rep.Header.Get("Content-Type"), "expected the content type of the stream")
			require.Empty(t, readBody(t, rep), "expected HEAD to return no body")

			// net/http discards the body of a HEAD reply, so the handler is called directly
			// to check that it does not iterate the collection; a GET writes the stream.
			for _, method := range []string{http.MethodHead, http.MethodGet} {
				req := httptest.NewRequest(method, objects, nil)
				req.SetPathValue("collectionID", "geese")
				rec := httptest.NewRecorder()

				require.NoError(t, srv.ListObjects(rec, req), "expected the stream to be written (%s)", method)
				require.Equal(t, http.StatusOK, rec.Code, "expected the status of the stream (%s)", method)
				require.Equal(t, method == http.MethodGet, rec.Body.Len() > 0, "expected a body only for GET (%s)", method)
			}
		})

		t.Run("Failed", func(t *testing.T) {
			tests := []struct {
				name   string
				path   string
				accept string
				err    error
			}{
				{name: "NotAcceptable", path: objects, accept: "application/msgpack", err: errors.ErrStreamNotAcceptable},
				{name: "UnknownAccept", path: objects, accept: "text/csv", err: errors.ErrStreamNotAcceptable},
				{name: "InvalidStart", path: objects + "?start=duck", err: errors.ErrInvalidObjectID},
				{name: "InvalidFlag", path: objects + "?tombstones=yes", err: errors.ErrInvalidListFlag},
				{name: "NoCollection", path: "/v1/collections/ducklings/objects", err: errors.ErrNoCollection},
			}

			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					header := http.Header{}
					if tc.accept != "" {
						header.Set("Accept", tc.accept)
					}

					rep := doRequest(t, srv, http.MethodGet, tc.path, nil, header)
					requireStreamError(t, rep, tc.accept, tc.err)
				})
			}
		})
	})

	t.Run("Versions", func(t *testing.T) {
		tests := []struct {
			name     string
			id       ulid.ULID
			versions []string
		}{
			{name: "Live", id: a, versions: []string{"8.1"}},
			{name: "Updated", id: b, versions: []string{"8.2", "8.1"}},
			{name: "Deleted", id: d, versions: []string{"8.2", "8.1"}},
			{name: "Destroyed", id: e, versions: []string{"8.2"}},
		}

		for _, tc := range tests {
			for _, format := range formats {
				t.Run(tc.name+"/"+format.name, func(t *testing.T) {
					rep := doRequest(t, srv, http.MethodGet, objects+"/"+tc.id.String()+"/versions", nil, http.Header{"Accept": format.accept})
					requireStatus(t, rep, http.StatusOK)
					require.Equal(t, format.contentType, rep.Header.Get("Content-Type"), "expected the content type of the stream format")

					stream := readStream(t, rep)
					require.Equal(t, tc.versions, stream.versions(), "expected every stored version from the newest to the oldest")
					for _, meta := range stream.objects {
						require.Equal(t, tc.id, meta.ObjectID, "expected only the versions of the object")
					}
					require.Equal(t, &api.StreamStatus{Code: http.StatusOK, Count: uint64(len(tc.versions))}, stream.status, "expected a complete stream")
				})
			}
		}

		t.Run("Tombstone", func(t *testing.T) {
			rep := doRequest(t, srv, http.MethodGet, objects+"/"+d.String()+"/versions", nil, nil)
			requireStatus(t, rep, http.StatusOK)

			stream := readStream(t, rep)
			require.True(t, stream.objects[0].IsTombstone(), "expected the tombstone of the deleted object first")
			require.Equal(t, `{"goose":3}`, string(stream.data[1]), "expected the document of the version before the tombstone")
		})

		t.Run("Failed", func(t *testing.T) {
			tests := []struct {
				name   string
				path   string
				accept string
				err    error
			}{
				{name: "NeverStored", path: objects + "/" + ulid.MakeSecure().String() + "/versions", err: errors.ErrNotFound},
				{name: "InvalidObjectID", path: objects + "/duck/versions", err: errors.ErrInvalidObjectID},
				{name: "NoCollection", path: "/v1/collections/ducklings/objects/" + a.String() + "/versions", err: errors.ErrNoCollection},
				{name: "NotAcceptable", path: objects + "/" + a.String() + "/versions", accept: "application/msgpack", err: errors.ErrStreamNotAcceptable},
			}

			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					header := http.Header{}
					if tc.accept != "" {
						header.Set("Accept", tc.accept)
					}

					rep := doRequest(t, srv, http.MethodGet, tc.path, nil, header)
					requireStreamError(t, rep, tc.accept, tc.err)
				})
			}
		})
	})

	t.Run("Count", func(t *testing.T) {
		tests := []struct {
			name       string
			collection string
			count      uint64
		}{
			{name: "Live", collection: "geese", count: 3},
			{name: "ByID", collection: geese.ID.String(), count: 3},
			{name: "Empty", collection: "swans", count: 0},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				rep := doRequest(t, srv, http.MethodGet, "/v1/collections/"+tc.collection+"/count", nil, nil)
				requireStatus(t, rep, http.StatusOK)

				reply := &api.CountReply{}
				require.NoError(t, json.Unmarshal(readBody(t, rep), reply), "could not decode the count reply")
				require.Equal(t, tc.count, reply.Count, "expected the number of live objects")

				rep = doRequest(t, srv, http.MethodGet, "/v1/collections/"+tc.collection+"/count", nil, http.Header{"Accept": {"application/honu+lani"}})
				requireStatus(t, rep, http.StatusOK)
				reply = &api.CountReply{}
				require.NoError(t, lani.Unmarshal(readBody(t, rep), reply), "could not decode the lani count reply")
				require.Equal(t, tc.count, reply.Count, "expected the number of live objects in lani")

				head := doRequest(t, srv, http.MethodHead, "/v1/collections/"+tc.collection, nil, nil)
				requireStatus(t, head, http.StatusOK)
				require.Equal(t, strconv.FormatUint(tc.count, 10), head.Header.Get(api.HeaderCount), "expected the count header on HEAD of the collection")
				require.Empty(t, readBody(t, head), "expected HEAD to return no body")

				get := doRequest(t, srv, http.MethodGet, "/v1/collections/"+tc.collection, nil, nil)
				requireStatus(t, get, http.StatusOK)
				require.Empty(t, get.Header.Get(api.HeaderCount), "expected GET of the collection not to count its objects")
			})
		}

		t.Run("Failed", func(t *testing.T) {
			requireError(t, doRequest(t, srv, http.MethodGet, "/v1/collections/ducklings/count", nil, nil), errors.ErrNoCollection)

			head := doRequest(t, srv, http.MethodHead, "/v1/collections/ducklings", nil, nil)
			require.Equal(t, http.StatusNotFound, head.StatusCode, "expected HEAD of a missing collection to be 404")
			require.Empty(t, head.Header.Get(api.HeaderCount), "expected no count header for a missing collection")
		})
	})
}

// Requires the error reply of a stream request that fails before the stream starts. A
// request without an Accept header receives the JSON reply of the error; an error for
// any other Accept header is rendered in the type that the error renderer negotiates,
// so only its status code is checked.
func requireStreamError(t *testing.T, rep *http.Response, accept string, err error) {
	t.Helper()
	if accept == "" {
		requireError(t, rep, err)
		return
	}

	expected := &api.StatusError{}
	require.True(t, errors.As(err, &expected), "expected %v to be a status error", err)
	require.Equal(t, expected.Code, rep.StatusCode, "expected the status code of %v", err)
}

// The objects and the final status of a stream, in either format.
type stream struct {
	objects []*metadata.Metadata
	data    [][]byte
	status  *api.StreamStatus
}

// Returns the object IDs of the objects in the stream, or nil if there are none.
func (s *stream) ids() (ids []ulid.ULID) {
	for _, meta := range s.objects {
		ids = append(ids, meta.ObjectID)
	}
	return ids
}

// Returns the versions of the objects in the stream.
func (s *stream) versions() (versions []string) {
	for _, meta := range s.objects {
		versions = append(versions, meta.Version.Scalar.String())
	}
	return versions
}

// Reads a stream in the format of its content type to the end of the body, and
// requires that it ends with exactly one status frame.
func readStream(t *testing.T, rep *http.Response) *stream {
	t.Helper()
	out := &stream{}

	switch rep.Header.Get("Content-Type") {
	case laniContentType:
		r := bufio.NewReader(rep.Body)
		for {
			kind, err := r.ReadByte()
			if err == io.EOF {
				break
			}
			require.NoError(t, err, "could not read the kind of a frame")
			require.Nil(t, out.status, "expected no frames after the status frame")

			switch kind {
			case api.FrameObject:
				payload, _, err := lani.ReadFrame(r)
				require.NoError(t, err, "could not read an object frame")
				out.add(t, object.Object(payload))
			case api.FrameStatus:
				out.status = &api.StreamStatus{}
				_, err := lani.ReadFrom(r, out.status)
				require.NoError(t, err, "could not read the status frame")
			default:
				require.Fail(t, "unknown frame kind", "kind %x", kind)
			}
		}

	case mime.JSON.ContentType():
		scanner := bufio.NewScanner(rep.Body)
		scanner.Buffer(make([]byte, 0, 64<<10), 32<<20)
		for scanner.Scan() {
			require.Nil(t, out.status, "expected no lines after the status line")

			frame := &jsonFrame{}
			require.NoError(t, json.Unmarshal(scanner.Bytes(), frame), "could not decode a line of the stream")
			require.True(t, (frame.Object == nil) != (frame.Status == nil), "expected each line to be an object or the status")

			if frame.Object != nil {
				out.objects = append(out.objects, frame.Object.Metadata)
				out.data = append(out.data, frame.Object.Data)
			} else {
				out.status = frame.Status
			}
		}
		require.NoError(t, scanner.Err(), "could not read the stream")

	default:
		require.Fail(t, "unexpected stream content type", rep.Header.Get("Content-Type"))
	}

	require.NotNil(t, out.status, "expected the stream to end with a status frame")
	return out
}

// Adds a stored object from a lani stream.
func (s *stream) add(t *testing.T, obj object.Object) {
	t.Helper()
	meta, err := obj.Metadata()
	require.NoError(t, err, "could not decode the metadata of a streamed object")

	data, err := obj.Data()
	require.NoError(t, err, "could not decode the document of a streamed object")

	s.objects = append(s.objects, meta)
	s.data = append(s.data, data)
}
