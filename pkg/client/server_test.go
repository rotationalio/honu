package client_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"time"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/metadata"
)

// The client speaks HTTP/2 to a Honu server unless it is configured to use HTTP/1.1.
func (s *clientSuite) TestProtocol() {
	for _, http1 := range []bool{false, true} {
		s.Run(fmt.Sprintf("HTTP1=%t", http1), func() {
			require := s.Require()

			var opts []client.ClientOption
			proto := 2
			if http1 {
				opts = append(opts, client.WithHTTP1())
				proto = 1
			}

			cli := s.client(opts...).(*client.APIv1)
			req, err := cli.NewRequest(s.T().Context(), http.MethodGet, "/v1/status", nil, nil)
			require.NoError(err, "could not create the request")

			status := &api.StatusReply{}
			rep, err := cli.Do(req, status, true)
			require.NoError(err, "expected the client to connect to the server")
			require.Equal(proto, rep.ProtoMajor, "expected the protocol of the reply")
			require.Equal("ok", status.Status, "expected the status of the server")
		})
	}
}

// Stopping a stream from a Honu server early releases the stream: the server stops
// writing it, so that it can be shut down at once, and the client's connection can be
// used for the next request. Since the test shuts its server down, it starts its own
// rather than using the suite's server.
func (s *clientSuite) TestServerStreamStopsEarly() {
	const (
		objects = 24
		size    = 1 << 20 // larger than the HTTP/2 flow control window when all are sent
	)

	for _, http1 := range []bool{false, true} {
		s.Run(fmt.Sprintf("HTTP1=%t", http1), func() {
			require := s.Require()
			ctx := s.T().Context()
			srv := honutest.New(s.T(), s.opts...)

			var opts []client.ClientOption
			if http1 {
				opts = append(opts, client.WithHTTP1())
			}
			cli := srv.Client(s.T(), opts...).(*client.APIv1)

			_, err := cli.CreateCollection(ctx, &metadata.Collection{Name: "herons"})
			require.NoError(err, "could not create the collection")

			doc := bytes.Repeat([]byte{'h'}, size)
			for range objects {
				_, err := cli.CreateObject(ctx, "herons", &client.Object{Metadata: &metadata.Metadata{MIME: "text/plain"}, Data: doc})
				require.NoError(err, "could not create an object")
			}

			req, err := cli.NewRequest(ctx, http.MethodGet, "/v1/collections/herons/objects", nil, nil)
			require.NoError(err, "could not create the request")
			stream, err := cli.Stream(req)
			require.NoError(err, "could not start the stream")

			var read int
			for obj, err := range stream.Objects() {
				require.NoError(err, "expected the stream to be read without an error")
				data, err := obj.Data()
				require.NoError(err, "could not read the document of a streamed object")
				require.Len(data, size, "expected the document of the streamed object")
				read++
				break
			}
			require.Equal(1, read, "expected to stop after the first object")
			require.Nil(stream.Status(), "expected no status from a stream that was stopped early")

			// The client can make the next request.
			_, err = cli.Status(ctx)
			require.NoError(err, "expected the client to make a request after stopping a stream")

			// A server that is still writing the stream (it has more objects than the
			// client's buffers hold) could not be shut down until its write timeout.
			shutdown, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			require.NoError(srv.Shutdown(shutdown), "expected the server to shut down at once, having stopped writing the stream")
		})
	}
}
