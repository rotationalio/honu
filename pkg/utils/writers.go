// Package utils holds small helpers that are shared by other packages.
package utils

import (
	"context"
	"io"
)

// CountWriter counts the bytes that are written through it to another writer. It is
// not safe to use from multiple goroutines.
type CountWriter struct {
	w io.Writer
	n int64
}

// NewCountWriter returns a CountWriter that writes to w.
func NewCountWriter(w io.Writer) *CountWriter {
	return &CountWriter{w: w}
}

// Write writes p to the underlying writer and counts the bytes that it wrote, even if
// it also returns an error.
func (c *CountWriter) Write(p []byte) (n int, err error) {
	n, err = c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// Count returns the number of bytes written to the underlying writer.
func (c *CountWriter) Count() int64 {
	return c.n
}

// ContextWriter writes to another writer until its context is done, which cancels a
// copy that only accepts a writer.
type ContextWriter struct {
	ctx context.Context
	w   io.Writer
}

// NewContextWriter returns a ContextWriter that writes to w until ctx is done.
func NewContextWriter(ctx context.Context, w io.Writer) *ContextWriter {
	return &ContextWriter{ctx: ctx, w: w}
}

// Write writes p to the underlying writer, or writes nothing and returns the error of
// the context if it is done. A write that has started is not interrupted.
func (c *ContextWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}
