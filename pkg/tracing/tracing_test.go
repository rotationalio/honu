package tracing

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/ulid"
)

func TestRequestID(t *testing.T) {
	tests := []struct {
		name     string
		ctx      context.Context
		expected string
		ok       bool
	}{
		{
			name:     "no request ID",
			ctx:      context.Background(),
			expected: "",
			ok:       false,
		},
		{
			name:     "empty request ID",
			ctx:      WithRequestID(context.Background(), ""),
			expected: "",
			ok:       false,
		},
		{
			name:     "request ID",
			ctx:      WithRequestID(context.Background(), "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3"),
			expected: "01KC5Q4ZJ2Y3M9N8P7R6S5T4V3",
			ok:       true,
		},
		{
			name:     "inner request ID replaces outer",
			ctx:      WithRequestID(WithRequestID(context.Background(), "outer"), "inner"),
			expected: "inner",
			ok:       true,
		},
		{
			name:     "request ID survives derived contexts",
			ctx:      context.WithValue(WithRequestID(context.Background(), "parent"), contextKeyUnknown, "other"),
			expected: "parent",
			ok:       true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			requestID, ok := RequestID(tc.ctx)
			require.Equal(t, tc.expected, requestID, "expected the request ID carried by the context")
			require.Equal(t, tc.ok, ok, "expected ok to report whether the context has a non-empty request ID")
		})
	}
}

func TestNewRequestID(t *testing.T) {
	first := NewRequestID()
	_, err := ulid.Parse(first)
	require.NoError(t, err, "expected the request ID to be a ULID so that request IDs sort by time")

	second := NewRequestID()
	require.NotEqual(t, first, second, "expected each request ID to be unique")
}

func TestContextKeyString(t *testing.T) {
	tests := []struct {
		key      contextKey
		expected string
	}{
		{contextKeyUnknown, "unknown"},
		{contextKeyRequestID, "requestID"},
		{contextKey(255), "unknown"},
	}

	for _, tc := range tests {
		t.Run(tc.expected, func(t *testing.T) {
			require.Equal(t, tc.expected, tc.key.String(), "expected a readable name for the context key")
		})
	}
}
