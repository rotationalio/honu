package client_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// A stream yields each object until its status frame, and ends with an error if the
// server ended it early or if it is truncated or malformed.
func TestStream(t *testing.T) {
	objects := []object.Object{testObject(t, "a"), testObject(t, "b"), testObject(t, "c")}

	tests := []struct {
		name    string
		body    func(w io.Writer)
		objects int               // the number of objects yielded before the end
		status  *api.StreamStatus // the status of the stream, nil if it has none
		err     error             // the error that ends the iteration
		serr    *api.StatusError  // the status error that ends the iteration
	}{
		{
			name:    "Complete",
			body:    func(w io.Writer) { writeObjects(w, objects...); writeStatus(w, 200, "", 3) },
			objects: 3,
			status:  &api.StreamStatus{Code: 200, Count: 3},
		},
		{
			name:   "Empty",
			body:   func(w io.Writer) { writeStatus(w, 200, "", 0) },
			status: &api.StreamStatus{Code: 200},
		},
		{
			name:    "EndedEarly",
			body:    func(w io.Writer) { writeObjects(w, objects[:2]...); writeStatus(w, 500, "internal server error", 2) },
			objects: 2,
			status:  &api.StreamStatus{Code: 500, Message: "internal server error", Count: 2},
			serr:    &api.StatusError{Code: 500, Reply: api.Reply{Error: "internal server error"}},
		},
		{
			name:    "NoStatus",
			body:    func(w io.Writer) { writeObjects(w, objects...) },
			objects: 3,
			err:     client.ErrTruncatedStream,
		},
		{
			name: "TruncatedFrame",
			body: func(w io.Writer) {
				writeObjects(w, objects[0])
				buf := &bytes.Buffer{}
				writeObjects(buf, objects[1])
				w.Write(buf.Bytes()[:buf.Len()-2])
			},
			objects: 1,
			err:     client.ErrTruncatedStream,
		},
		{
			name: "TruncatedStatus",
			body: func(w io.Writer) { w.Write([]byte{api.FrameStatus}) },
			err:  client.ErrTruncatedStream,
		},
		{
			name: "NoFrames",
			body: func(w io.Writer) {},
			err:  client.ErrTruncatedStream,
		},
		{
			name:    "UnknownFrame",
			body:    func(w io.Writer) { writeObjects(w, objects[0]); w.Write([]byte{0x07, 0x00}) },
			objects: 1,
			err:     client.ErrUnknownFrame,
		},
		{
			name:   "AfterStatus",
			body:   func(w io.Writer) { writeStatus(w, 200, "", 0); writeObjects(w, objects[0]) },
			status: &api.StreamStatus{Code: 200},
			err:    client.ErrTrailingFrames,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", mime.HONU.ContentType())
				tc.body(w)
			}))

			stream := openStream(t, srv)

			var (
				yielded []object.Object
				err     error
			)
			for obj, ierr := range stream.Objects() {
				if ierr != nil {
					require.Nil(t, obj, "expected no object with an error")
					err = ierr
					continue
				}
				require.Nil(t, err, "expected no objects after an error")
				yielded = append(yielded, obj)
			}

			require.Len(t, yielded, tc.objects, "expected the objects before the end of the stream")
			for i, obj := range yielded {
				require.Equal(t, objects[i], obj, "expected the objects in the order of the stream")
			}
			require.Equal(t, tc.status, stream.Status(), "expected the status of the stream")

			switch {
			case tc.serr != nil:
				requireStatusError(t, err, tc.serr)
			case tc.err != nil:
				require.ErrorIs(t, err, tc.err, "expected the error that ends the stream")
			default:
				require.NoError(t, err, "expected the stream to end without an error")
			}
		})
	}
}

// A request for a stream fails before the stream starts if the reply is an error or is
// not lani.
func TestStreamNotStarted(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		check   func(t *testing.T, err error)
	}{
		{
			name:    "StatusError",
			handler: renderError(errors.ErrNoCollection),
			check:   func(t *testing.T, err error) { requireStatusError(t, err, errors.ErrNoCollection) },
		},
		{
			name: "JSON",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", mime.JSON.ContentType())
				w.Write([]byte(`{"status":{"code":200}}`))
			},
			check: func(t *testing.T, err error) {
				require.ErrorIs(t, err, client.ErrUnexpectedContentType, "expected a stream that is not lani to be rejected")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var accepted string
			srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				accepted = r.Header.Get("Accept")
				tc.handler(w, r)
			}))

			// Streams are lani whatever the format of the client.
			cli := newAPI(t, srv, client.WithFormat(mime.JSON))
			req, err := cli.NewRequest(t.Context(), http.MethodGet, "/v1/collections/ducks/objects", nil, nil)
			require.NoError(t, err, "could not create the request")

			stream, err := cli.Stream(req)
			require.Nil(t, stream, "expected no stream with an error")
			require.Equal(t, mime.HONU.String(), accepted, "expected a stream request to accept lani")
			tc.check(t, err)
		})
	}
}

// Stopping early, or cancelling the context of the request, closes the stream so that
// the server stops writing it, over HTTP/2 and HTTP/1.1.
func TestStreamStopsEarly(t *testing.T) {
	for _, http1 := range []bool{false, true} {
		for _, cancel := range []bool{false, true} {
			name := fmt.Sprintf("HTTP1=%t/Cancel=%t", http1, cancel)
			t.Run(name, func(t *testing.T) {
				done := make(chan struct{})
				srv := newServer(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer close(done)
					w.Header().Set("Content-Type", mime.HONU.ContentType())
					rc := http.NewResponseController(w)

					// An endless stream, which ends only when the client goes away.
					for {
						writeObjects(w, testObject(t, "endless"))
						rc.Flush()

						select {
						case <-r.Context().Done():
							return
						case <-time.After(5 * time.Millisecond):
						}
					}
				}))

				var opts []client.ClientOption
				if http1 {
					opts = append(opts, client.WithHTTP1())
				}
				cli := newAPI(t, srv, opts...)

				ctx, stop := context.WithCancel(t.Context())
				defer stop()

				req, err := cli.NewRequest(ctx, http.MethodGet, "/v1/collections/ducks/objects", nil, nil)
				require.NoError(t, err, "could not create the request")
				stream, err := cli.Stream(req)
				require.NoError(t, err, "could not start the stream")

				var (
					count int
					last  error
				)
				for obj, err := range stream.Objects() {
					if err != nil {
						last = err
						continue
					}
					require.NotNil(t, obj, "expected an object")
					count++

					if count == 3 {
						if !cancel {
							break
						}
						stop()
					}
				}

				require.GreaterOrEqual(t, count, 3, "expected the objects read before stopping")
				if cancel {
					require.ErrorIs(t, last, context.Canceled, "expected the stream to end with the cancellation")
				}

				select {
				case <-done:
				case <-time.After(5 * time.Second):
					require.Fail(t, "expected the server to stop writing the stream when the client stops reading it")
				}
			})
		}
	}
}

// A list of objects is streamed from a Honu server, ending with its status frame.
func TestStreamFromServer(t *testing.T) {
	uri := startHonu(t)
	cli, err := client.New(uri)
	require.NoError(t, err, "could not create the client")

	_, err = cli.CreateCollection(t.Context(), &metadata.Collection{Name: "ducks"})
	require.NoError(t, err, "could not create the collection")

	// Objects are created with plain HTTP until the client has object methods. Each
	// request has its own connection, so that no idle connection delays the shutdown of
	// the server (see golang/go#22682).
	poster := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	base := "http://" + strings.TrimSuffix(strings.TrimPrefix(uri, "honu://"), "?tlsmode=disable")
	created := make(map[ulid.ULID]string)
	for i := range 5 {
		oid := ulid.MakeSecure()
		doc := fmt.Sprintf(`{"duck":%d}`, i)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/v1/collections/ducks/objects", strings.NewReader(doc))
		require.NoError(t, err, "could not create the request for an object")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.HeaderObjectID, oid.String())

		rep, err := poster.Do(req)
		require.NoError(t, err, "could not create an object")
		rep.Body.Close()
		require.Equal(t, http.StatusCreated, rep.StatusCode, "expected the object to be created")
		created[oid] = doc
	}

	v1 := cli.(*client.APIv1)
	req, err := v1.NewRequest(t.Context(), http.MethodGet, "/v1/collections/ducks/objects", nil, nil)
	require.NoError(t, err, "could not create the request")
	stream, err := v1.Stream(req)
	require.NoError(t, err, "could not start the stream")

	streamed := make(map[ulid.ULID]string)
	for obj, err := range stream.Objects() {
		require.NoError(t, err, "expected the stream to end without an error")

		meta, err := obj.Metadata()
		require.NoError(t, err, "could not decode the metadata of a streamed object")
		data, err := obj.Data()
		require.NoError(t, err, "could not decode the document of a streamed object")
		streamed[meta.ObjectID] = string(data)
	}

	require.Equal(t, created, streamed, "expected every created object in the stream")
	require.Equal(t, &api.StreamStatus{Code: 200, Count: 5}, stream.Status(), "expected the status frame of a complete stream")
}

// Opens a stream of the objects in a collection from the test server.
func openStream(t *testing.T, srv *httptest.Server) *client.Stream {
	t.Helper()
	cli := newAPI(t, srv)
	req, err := cli.NewRequest(t.Context(), http.MethodGet, "/v1/collections/ducks/objects", nil, nil)
	require.NoError(t, err, "could not create the request")
	stream, err := cli.Stream(req)
	require.NoError(t, err, "could not start the stream")
	return stream
}

// Returns a client of the test server with TLS disabled.
func newAPI(t *testing.T, srv *httptest.Server, opts ...client.ClientOption) *client.APIv1 {
	t.Helper()
	cli, err := client.New(dsnFor(srv, client.TLSDisable), opts...)
	require.NoError(t, err, "could not create the client")
	return cli.(*client.APIv1)
}

// Returns a stored object with the document.
func testObject(t *testing.T, doc string) object.Object {
	t.Helper()
	meta := &metadata.Metadata{
		ObjectID: ulid.MakeSecure(),
		MIME:     "text/plain",
		Version:  &metadata.Version{Scalar: lamport.Scalar{PID: 8, VID: 1}},
	}
	obj, err := object.Marshal(meta, []byte(doc))
	require.NoError(t, err, "could not marshal the test object")
	return obj
}

// Writes each object as an object frame, as the server does.
func writeObjects(w io.Writer, objects ...object.Object) {
	for _, obj := range objects {
		w.Write([]byte{api.FrameObject})
		lani.WriteFrame(w, obj)
	}
}

// Writes the status frame, as the server does.
func writeStatus(w io.Writer, code int, message string, count uint64) {
	w.Write([]byte{api.FrameStatus})
	lani.WriteTo(w, &api.StreamStatus{Code: code, Message: message, Count: count})
}
