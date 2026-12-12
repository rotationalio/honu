package client_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/honutest"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
)

// The client speaks HTTP/2 to a Honu server, in cleartext and over TLS, unless it is
// configured to use HTTP/1.1.
func TestServerProtocol(t *testing.T) {
	servers := []struct {
		name string
		opts []honutest.Option
	}{
		{"Cleartext", nil},
		{"TLS", []honutest.Option{honutest.WithTLS()}},
		{"MutualTLS", []honutest.Option{honutest.WithMutualTLS()}},
	}

	for _, s := range servers {
		t.Run(s.name, func(t *testing.T) {
			srv := honutest.New(t, s.opts...)

			for _, http1 := range []bool{false, true} {
				var opts []client.ClientOption
				proto := 2
				if http1 {
					opts = append(opts, client.WithHTTP1())
					proto = 1
				}

				cli := srv.Client(t, opts...).(*client.APIv1)
				req, err := cli.NewRequest(t.Context(), http.MethodGet, "/v1/status", nil, nil)
				require.NoError(t, err, "could not create the request")

				status := &api.StatusReply{}
				rep, err := cli.Do(req, status, true)
				require.NoError(t, err, "expected the client to connect to the server (HTTP1=%t)", http1)
				require.Equal(t, proto, rep.ProtoMajor, "expected the protocol of the reply (HTTP1=%t)", http1)
				require.Equal(t, "ok", status.Status, "expected the status of the server (HTTP1=%t)", http1)
			}
		})
	}
}

// Stopping a stream from a Honu server early releases the stream: the server stops
// writing it, so that it can be shut down at once, and the client's connection can be
// used for the next request.
func TestServerStreamStopsEarly(t *testing.T) {
	const (
		objects = 24
		size    = 1 << 20 // larger than the HTTP/2 flow control window when all are sent
	)

	for _, http1 := range []bool{false, true} {
		t.Run(fmt.Sprintf("HTTP1=%t", http1), func(t *testing.T) {
			srv := honutest.New(t)

			var opts []client.ClientOption
			if http1 {
				opts = append(opts, client.WithHTTP1())
			}
			cli := srv.Client(t, opts...).(*client.APIv1)

			_, err := cli.CreateCollection(t.Context(), &metadata.Collection{Name: "herons"})
			require.NoError(t, err, "could not create the collection")

			// Objects are created with plain HTTP until the client has object methods.
			poster := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
			doc := bytes.Repeat([]byte{'h'}, size)
			for range objects {
				rep, err := poster.Post(srv.URL()+"/v1/collections/herons/objects", mime.TEXT.ContentType(), bytes.NewReader(doc))
				require.NoError(t, err, "could not create an object")
				rep.Body.Close()
				require.Equal(t, http.StatusCreated, rep.StatusCode, "expected the object to be created")
			}

			req, err := cli.NewRequest(t.Context(), http.MethodGet, "/v1/collections/herons/objects", nil, nil)
			require.NoError(t, err, "could not create the request")
			stream, err := cli.Stream(req)
			require.NoError(t, err, "could not start the stream")

			var read int
			for obj, err := range stream.Objects() {
				require.NoError(t, err, "expected the stream to be read without an error")
				data, err := obj.Data()
				require.NoError(t, err, "could not read the document of a streamed object")
				require.Len(t, data, size, "expected the document of the streamed object")
				read++
				break
			}
			require.Equal(t, 1, read, "expected to stop after the first object")
			require.Nil(t, stream.Status(), "expected no status from a stream that was stopped early")

			// The client can make the next request.
			_, err = cli.Status(t.Context())
			require.NoError(t, err, "expected the client to make a request after stopping a stream")

			// A server that is still writing the stream (it has more objects than the
			// client's buffers hold) could not be shut down until its write timeout.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			require.NoError(t, srv.Shutdown(ctx), "expected the server to shut down at once, having stopped writing the stream")
		})
	}
}
