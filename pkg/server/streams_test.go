package server

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/lani/golden"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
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

// The test lists are larger than the flow control windows of the HTTP/2 client and the
// socket buffers, so that the server cannot write the whole list before the client
// reads it, and its read transaction stays open until the client reads the end of the
// stream, abandons it, or stalls for longer than the write timeout.
const (
	bigStreamObjects = 16
	bigStreamDocSize = 1 << 20
	bigStreamTimeout = 500 * time.Millisecond
)

// Lists of objects are streamed over HTTP/2, with and without TLS: frames arrive while
// the server is still writing the list, and the read transaction of the list is
// released when the stream ends, when the client abandons it, and when the client
// stops reading it for longer than the write timeout.
func TestStreamHTTP2(t *testing.T) {
	chain := certstest.NewCA(t, 0).Issue(t)
	writeTimeout := func(conf *config.Config) { conf.WriteTimeout = bigStreamTimeout }

	cleartext, _ := newServer(t, writeTimeout)
	secure, _ := newServer(t, writeTimeout, withTLS(chain.WriteFile(t), false))
	clientTLS := &tls.Config{RootCAs: chain.RootPool()}

	serve(t, cleartext)
	serveWith(t, secure, newClient(t, clientTLS, 2))

	transports := []struct {
		name   string
		server *Server
		tls    *tls.Config
	}{
		{"HTTP/2", cleartext, nil},
		{"HTTP/2+TLS", secure, clientTLS},
	}

	for _, tc := range transports {
		t.Run(tc.name, func(t *testing.T) {
			srv := tc.server
			ids := createBigObjects(t, srv)
			client := newClient(t, tc.tls, 2)

			// Returns the number of open read transactions in the database of the server.
			openTx := func() int { return srv.db.DB().Stats().OpenTxN }

			// Starts a lani stream of the list and reads its first frame.
			start := func(t *testing.T) (*http.Response, *bufio.Reader) {
				t.Helper()
				req, err := http.NewRequest(http.MethodGet, srv.URL()+"/v1/collections/herons/objects", nil)
				require.NoError(t, err, "could not create the request")
				req.Header.Set("Accept", "application/honu+lani")

				rep, err := client.Do(req)
				require.NoError(t, err, "expected the stream to start")
				t.Cleanup(func() { rep.Body.Close() })
				require.Equal(t, 2, rep.ProtoMajor, "expected the stream to use HTTP/2")
				requireStatus(t, rep, http.StatusOK)

				r := bufio.NewReader(rep.Body)
				kind, err := r.ReadByte()
				require.NoError(t, err, "could not read the kind of the first frame")
				require.Equal(t, api.FrameObject, kind, "expected an object frame first")

				payload, _, err := lani.ReadFrame(r)
				require.NoError(t, err, "could not read the first frame")
				meta, err := object.Object(payload).Metadata()
				require.NoError(t, err, "could not decode the first object")
				require.Equal(t, ids[0], meta.ObjectID, "expected the first object of the list")
				return rep, r
			}

			t.Run("Complete", func(t *testing.T) {
				rep, r := start(t)

				// The server cannot have written the whole list, so it is still in its
				// read transaction while the client reads the first frame.
				require.Equal(t, 1, openTx(), "expected the read transaction of the stream to be open while it is written")

				// The client reads slowly, so that the stream runs for longer than the write
				// timeout, which cuts it off unless the deadline is extended for each frame.
				began := time.Now()
				body := &slowReader{r: r, delay: bigStreamTimeout / 4, every: bigStreamDocSize}
				stream := readStream(t, &http.Response{Header: rep.Header, Body: io.NopCloser(body)})
				require.Greater(t, time.Since(began), bigStreamTimeout, "expected the stream to run for longer than the write timeout")
				require.Equal(t, ids[1:], stream.ids(), "expected the rest of the list after the first frame")
				require.Equal(t, &api.StreamStatus{Code: http.StatusOK, Count: bigStreamObjects}, stream.status, "expected a complete stream")
				require.Eventually(t, func() bool { return openTx() == 0 }, waitTimeout, 10*time.Millisecond, "expected the read transaction to be released when the stream ends")
			})

			t.Run("Abandoned", func(t *testing.T) {
				rep, _ := start(t)
				require.Equal(t, 1, openTx(), "expected the read transaction of the stream to be open while it is written")

				// Closing the body before the end of the stream resets the HTTP/2 stream.
				rep.Body.Close()
				require.Eventually(t, func() bool { return openTx() == 0 }, waitTimeout, 10*time.Millisecond, "expected the read transaction to be released when the client abandons the stream")
			})

			t.Run("Stalled", func(t *testing.T) {
				start(t)
				require.Equal(t, 1, openTx(), "expected the read transaction of the stream to be open while it is written")

				// The client keeps the stream open without reading it, so the server's
				// write blocks until the write deadline cuts it off.
				began := time.Now()
				require.Eventually(t, func() bool { return openTx() == 0 }, waitTimeout+bigStreamTimeout, 10*time.Millisecond, "expected the read transaction to be released when the client stalls")
				require.GreaterOrEqual(t, time.Since(began), bigStreamTimeout/2, "expected the stream to be cut off by the write deadline rather than end on its own")
			})
		})
	}
}

// Creates the big objects of the test streams in a new herons collection directly in
// the store, and returns their IDs in list order.
func createBigObjects(t *testing.T, srv *Server) []ulid.ULID {
	t.Helper()
	herons := &metadata.Collection{Name: "herons"}
	require.NoError(t, srv.db.New(herons), "could not create the herons collection")

	ids := make([]ulid.ULID, bigStreamObjects)
	doc := bytes.Repeat([]byte{'h'}, bigStreamDocSize)

	err := srv.db.Update(func(tx *store.Tx) error {
		c, err := tx.Collection(herons.ID)
		if err != nil {
			return err
		}

		for i := range ids {
			meta := &metadata.Metadata{MIME: "text/plain"}
			if err = c.Create(meta, doc); err != nil {
				return err
			}
			ids[i] = meta.ObjectID
		}
		return nil
	})
	require.NoError(t, err, "could not create the big objects")

	slices.SortFunc(ids, func(a, b ulid.ULID) int { return a.Compare(b) })
	return ids
}

// A stream that fails part of the way ends with the status of the error, after the
// objects that were sent; the message of an internal error is not sent.
func TestStreamFailure(t *testing.T) {
	srv, _ := newServer(t)

	meta := &metadata.Metadata{ObjectID: ulid.MakeSecure(), MIME: "text/plain", Version: &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 1}}}
	valid, err := object.Marshal(meta, []byte("heron"))
	require.NoError(t, err, "could not marshal the test object")

	tests := []struct {
		name     string
		accept   string
		objects  []object.Object
		err      error
		expected *api.StreamStatus
	}{
		{name: "StatusErrorLani", accept: "application/honu+lani", objects: []object.Object{valid}, err: errors.ErrNotImplemented, expected: &api.StreamStatus{Code: http.StatusNotImplemented, Message: errors.ErrNotImplemented.Reply.Error, Count: 1}},
		{name: "StatusErrorJSON", accept: "application/json", objects: []object.Object{valid}, err: errors.ErrNotImplemented, expected: &api.StreamStatus{Code: http.StatusNotImplemented, Message: errors.ErrNotImplemented.Reply.Error, Count: 1}},
		{name: "InternalError", accept: "application/json", objects: []object.Object{valid, valid}, err: errStreamSecret, expected: &api.StreamStatus{Code: http.StatusInternalServerError, Message: errors.ErrInternal.Reply.Error, Count: 2}},
		{name: "UndecodableJSON", accept: "application/json", objects: []object.Object{valid, {0xff}}, expected: &api.StreamStatus{Code: http.StatusInternalServerError, Message: errors.ErrInternal.Reply.Error, Count: 1}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/collections/herons/objects", nil)
			req.Header.Set("Accept", tc.accept)
			rec := httptest.NewRecorder()

			stream, err := srv.newStream(rec, req)
			require.NoError(t, err, "expected the stream format to be negotiated")

			err = stream.objects(req, &fakeIterator{objects: tc.objects, err: tc.err})
			require.Error(t, err, "expected the error to be returned so that the handler logs it")
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected the error of the iterator")
			}

			rep := rec.Result()
			require.Equal(t, http.StatusOK, rep.StatusCode, "expected the stream to have started before it failed")
			got := readStream(t, rep)
			require.Equal(t, tc.expected, got.status, "expected the status of the error in the status frame")
			require.Len(t, got.objects, int(tc.expected.Count), "expected the objects sent before the error")
		})
	}
}

// A reader that sleeps for delay after every so many bytes that it reads.
type slowReader struct {
	r     io.Reader
	delay time.Duration
	every int
	read  int
}

func (s *slowReader) Read(p []byte) (n int, err error) {
	if s.read >= s.every {
		time.Sleep(s.delay)
		s.read = 0
	}

	n, err = s.r.Read(p)
	s.read += n
	return n, err
}

// An internal error whose message must never be sent in a stream.
var errStreamSecret = errors.New("bbolt: secret stream detail")

// An iterator over a list of objects that ends with an error, if one is set.
type fakeIterator struct {
	objects []object.Object
	err     error
	index   int
}

func (i *fakeIterator) Next() bool {
	if i.index >= len(i.objects) {
		return false
	}
	i.index++
	return true
}

func (i *fakeIterator) Object() object.Object {
	if i.index == 0 || i.index > len(i.objects) {
		return nil
	}
	return i.objects[i.index-1]
}

func (i *fakeIterator) Error() error {
	if i.index >= len(i.objects) {
		return i.err
	}
	return nil
}

func (*fakeIterator) Key() keys.Key    { return nil }
func (*fakeIterator) Seek([]byte) bool { return false }
func (*fakeIterator) Prev() bool       { return false }
func (*fakeIterator) First() bool      { return false }
func (*fakeIterator) Last() bool       { return false }
func (*fakeIterator) Release()         {}

// Writes the objects of each object stream golden vector with a stream writer, and
// checks that the server sends the bytes of the vector in lani and the lines of the
// vector's JSON in newline-delimited JSON, so that the vectors describe what the
// server sends rather than a copy of its format.
func TestStreamGoldenVectors(t *testing.T) {
	for _, vector := range golden.Vectors() {
		if vector.Type != golden.TypeObjectStream {
			continue
		}

		stream := vector.Value.(*golden.ObjectStream)
		write := func(t *testing.T, rec *httptest.ResponseRecorder, laniFormat bool) {
			writer := &streamWriter{w: rec, rc: http.NewResponseController(rec), lani: laniFormat}
			if !laniFormat {
				writer.enc = json.NewEncoder(rec)
			}

			writer.start()
			for _, obj := range stream.Objects {
				stored, err := object.Marshal(obj.Metadata, obj.Data)
				require.NoError(t, err, "the object of the vector must be stored")
				require.NoError(t, writer.object(stored), "the object must be written to the stream")
			}
			require.NoError(t, writer.status(stream.Status.Code, stream.Status.Message), "the status must be written to the stream")
		}

		t.Run(vector.Name+"/lani", func(t *testing.T) {
			expected, err := vector.Encode()
			require.NoError(t, err, "the vector must encode")

			rec := httptest.NewRecorder()
			write(t, rec, true)
			require.Equal(t, hex.EncodeToString(expected), hex.EncodeToString(rec.Body.Bytes()), "the server must send the bytes of the golden vector")
		})

		t.Run(vector.Name+"/json", func(t *testing.T) {
			data, err := vector.JSON()
			require.NoError(t, err, "the vector must be described in JSON")

			var expected []json.RawMessage
			require.NoError(t, json.Unmarshal(data, &expected), "the JSON of a stream vector must be a list of lines")

			rec := httptest.NewRecorder()
			write(t, rec, false)
			lines := bytes.Split(bytes.TrimSpace(rec.Body.Bytes()), []byte{'\n'})
			require.Len(t, lines, len(expected), "the server must send a line for each line of the golden vector")
			for i, line := range lines {
				require.JSONEq(t, string(expected[i]), string(line), "the server must send the lines of the golden vector")
			}
		})
	}
}
