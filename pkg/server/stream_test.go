package server

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/certs/certstest"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/server/handler"
	"go.rtnl.ai/honu/pkg/server/response"
)

// The test streams write a chunk every streamInterval for streamChunks chunks, which
// takes more than twice as long as the server's write timeout.
const (
	streamWriteTimeout = 150 * time.Millisecond
	streamInterval     = 50 * time.Millisecond
	streamChunks       = 8
)

// A handler that streams for longer than the write timeout completes if it extends its
// write deadline before each write, and is cut off if it does not, over HTTP/1.1 and
// HTTP/2, with and without TLS.
func TestStreamExtendsWriteDeadline(t *testing.T) {
	chain := certstest.NewCA(t, 0).Issue(t)
	writeTimeout := func(conf *config.Config) { conf.WriteTimeout = streamWriteTimeout }

	cleartext, _ := newServer(t, writeTimeout)
	secure, _ := newServer(t, writeTimeout, withTLS(chain.WriteFile(t), false))
	clientTLS := &tls.Config{RootCAs: chain.RootPool()}

	for _, srv := range []*Server{cleartext, secure} {
		// The streams test the write deadline, not authentication, so they are public.
		srv.addPublic("GET /test/stream", streamHandler(t, true))
		srv.addPublic("GET /test/stream/cutoff", streamHandler(t, false))
	}
	serve(t, cleartext)
	serveWith(t, secure, newClient(t, clientTLS, 2))

	transports := []struct {
		name    string
		server  *Server
		tls     *tls.Config
		version int
	}{
		{"HTTP/1.1", cleartext, nil, 1},
		{"HTTP/2", cleartext, nil, 2},
		{"HTTP/1.1+TLS", secure, clientTLS, 1},
		{"HTTP/2+TLS", secure, clientTLS, 2},
	}

	for _, tc := range transports {
		t.Run(tc.name, func(t *testing.T) {
			client := newClient(t, tc.tls, tc.version)

			t.Run("Extended", func(t *testing.T) {
				rep, err := client.Get(tc.server.URL() + "/test/stream")
				require.NoError(t, err, "expected the stream to start")
				defer rep.Body.Close()
				require.Equal(t, tc.version, rep.ProtoMajor, "expected the stream to use %s", tc.name)

				body, err := io.ReadAll(rep.Body)
				require.NoError(t, err, "expected a stream that extends its deadline to run past the write timeout")
				require.Equal(t, expectedStream(), string(body), "expected every chunk of the stream")
			})

			t.Run("CutOff", func(t *testing.T) {
				rep, err := client.Get(tc.server.URL() + "/test/stream/cutoff")
				require.NoError(t, err, "expected the stream to start")
				defer rep.Body.Close()

				// The write timeout closes the connection for HTTP/1.1 or resets the
				// stream for HTTP/2, so reading fails or ends before the last chunk.
				body, err := io.ReadAll(rep.Body)
				if err == nil {
					require.Less(t, len(body), len(expectedStream()), "expected a stream that does not extend its deadline to be cut off")
				}
			})
		})
	}
}

// Returns a handler that streams streamChunks chunks, extending its write deadline
// before each write if extend is true. Write errors are ignored, since the test
// checks what the client received.
func streamHandler(t *testing.T, extend bool) handler.Func {
	return func(w http.ResponseWriter, r *http.Request) error {
		rc := http.NewResponseController(w)
		for i := range streamChunks {
			if i > 0 {
				time.Sleep(streamInterval)
			}

			if extend {
				if err := response.ExtendWriteDeadline(w, streamWriteTimeout); err != nil {
					t.Errorf("could not extend the write deadline: %s", err)
					return nil
				}
			}

			fmt.Fprintf(w, "chunk %d\n", i)
			rc.Flush()
		}
		return nil
	}
}

// Returns the body of a stream that is not cut off.
func expectedStream() (body string) {
	for i := range streamChunks {
		body += fmt.Sprintf("chunk %d\n", i)
	}
	return body
}
