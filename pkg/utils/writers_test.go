package utils_test

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/utils"
)

func TestCountWriter(t *testing.T) {
	var buf bytes.Buffer
	w := utils.NewCountWriter(&buf)
	require.Zero(t, w.Count(), "expected no bytes before the first write")

	for _, s := range []string{"green ", "", "turtle"} {
		n, err := io.WriteString(w, s)
		require.NoError(t, err, "could not write")
		require.Equal(t, len(s), n, "expected the whole string to be written")
	}

	require.Equal(t, int64(12), w.Count(), "expected the bytes of every write to be counted")
	require.Equal(t, "green turtle", buf.String(), "expected the bytes to reach the writer")
}

// The bytes that a failed write did write are counted.
func TestCountWriterError(t *testing.T) {
	w := utils.NewCountWriter(&shortWriter{})
	n, err := w.Write([]byte("turtle"))
	require.ErrorIs(t, err, io.ErrShortWrite, "expected the error of the writer")
	require.Equal(t, 2, n, "expected the number of bytes that were written")
	require.Equal(t, int64(2), w.Count(), "expected the bytes that were written to be counted")
}

func TestContextWriter(t *testing.T) {
	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	w := utils.NewContextWriter(ctx, &buf)

	n, err := io.WriteString(w, "green")
	require.NoError(t, err, "could not write before the context is canceled")
	require.Equal(t, 5, n, "expected the whole string to be written")

	cancel()
	n, err = io.WriteString(w, "turtle")
	require.ErrorIs(t, err, context.Canceled, "expected the error of the context")
	require.Zero(t, n, "expected nothing to be written")
	require.Equal(t, "green", buf.String(), "expected nothing to reach the writer after the cancel")
}

// A writer that writes two bytes and then fails.
type shortWriter struct{}

func (shortWriter) Write([]byte) (int, error) {
	return 2, io.ErrShortWrite
}
