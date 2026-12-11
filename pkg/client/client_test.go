package client_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/tracing"
	"go.rtnl.ai/ulid"
)

var (
	ctx = context.Background()
)

func TestStatus(t *testing.T) {
	fixture := &api.StatusReply{}
	err := loadFixture("testdata/statusOK.json", fixture)
	require.NoError(t, err, "could not load status ok fixture")

	_, cli := testServer(t, &testServerConfig{
		expectedMethod: http.MethodGet,
		expectedPath:   "/v1/status",
		fixture:        fixture,
		statusCode:     http.StatusOK,
	})

	rep, err := cli.Status(ctx)
	require.NoError(t, err, "could not execute status request")
	require.Equal(t, fixture, rep, "expected reply to be equal to fixture")
}

func TestRequestIDHeader(t *testing.T) {
	cli, err := client.New("http://localhost:3264")
	require.NoError(t, err, "could not create api client")

	t.Run("FromContext", func(t *testing.T) {
		ctx := tracing.WithRequestID(context.Background(), "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3")
		req, err := cli.(*client.APIv1).NewRequest(ctx, http.MethodGet, "/v1/status", nil, nil)
		require.NoError(t, err, "could not create request")
		require.Equal(t, "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3", req.Header.Get(tracing.RequestIDHeader), "expected the request ID on the context to be sent so the server can log it")
	})

	t.Run("Generated", func(t *testing.T) {
		req, err := cli.(*client.APIv1).NewRequest(context.Background(), http.MethodGet, "/v1/status", nil, nil)
		require.NoError(t, err, "could not create request")

		requestID := req.Header.Get(tracing.RequestIDHeader)
		_, err = ulid.Parse(requestID)
		require.NoError(t, err, "expected a generated ULID request ID when the context has none")
	})

	t.Run("EmptyInContext", func(t *testing.T) {
		ctx := tracing.WithRequestID(context.Background(), "")
		req, err := cli.(*client.APIv1).NewRequest(ctx, http.MethodGet, "/v1/status", nil, nil)
		require.NoError(t, err, "could not create request")
		require.NotEmpty(t, req.Header.Get(tracing.RequestIDHeader), "expected an empty request ID on the context to be replaced with a generated one")
	})
}

// The User-Agent identifies the client and the version of Honu it was built from.
func TestUserAgent(t *testing.T) {
	cli, err := client.New("http://localhost:3264")
	require.NoError(t, err, "could not create api client")

	req, err := cli.(*client.APIv1).NewRequest(context.Background(), http.MethodGet, "/v1/status", nil, nil)
	require.NoError(t, err, "could not create request")
	require.Equal(t, "HonuDB API Client/"+pkg.Version(false), req.Header.Get("User-Agent"), "expected the user agent to carry the version of the client")
}

type testServerConfig struct {
	expectedMethod string
	expectedPath   string
	statusCode     int
	fixture        any
}

func testServer(t *testing.T, conf *testServerConfig) (*httptest.Server, client.Client) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != conf.expectedMethod {
			http.Error(w, fmt.Sprintf("expected method %s got %s", conf.expectedMethod, r.Method), http.StatusExpectationFailed)
			return
		}

		if r.URL.Path != conf.expectedPath {
			http.Error(w, fmt.Sprintf("expected path %s got %s", conf.expectedPath, r.URL.Path), http.StatusExpectationFailed)
			return
		}

		if conf.statusCode == 0 {
			conf.statusCode = http.StatusOK
		}

		w.Header().Add("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(conf.statusCode)
		json.NewEncoder(w).Encode(conf.fixture)
	}))

	// Ensure the server is closed when the test is complete
	t.Cleanup(ts.Close)

	cli, err := client.New(ts.URL)
	require.NoError(t, err, "could not create api client")
	return ts, cli
}

func loadFixture(path string, v any) (err error) {
	var f *os.File
	if f, err = os.Open(path); err != nil {
		return err
	}
	defer f.Close()
	return json.NewDecoder(f).Decode(v)
}
