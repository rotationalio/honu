package token_test

import (
	"encoding"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/auth/token"
	"go.rtnl.ai/ulid"
)

var (
	_ encoding.TextMarshaler   = (*token.Header)(nil)
	_ encoding.TextUnmarshaler = (*token.Header)(nil)
	_ encoding.TextAppender    = (*token.Header)(nil)
	_ encoding.TextMarshaler   = (*token.Claims)(nil)
	_ encoding.TextUnmarshaler = (*token.Claims)(nil)
	_ encoding.TextAppender    = (*token.Claims)(nil)
	_ json.Marshaler           = (*token.Claims)(nil)
	_ json.Unmarshaler         = (*token.Claims)(nil)
	_ encoding.TextMarshaler   = (*token.Signature)(nil)
	_ encoding.TextUnmarshaler = (*token.Signature)(nil)
	_ encoding.TextAppender    = (*token.Signature)(nil)
)

var notBefore = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

// Returns the claims of a token issued at the time and valid for an hour.
func claimsAt(issued time.Time) token.Claims {
	return token.Claims{
		Subject:   ulid.Make().String(),
		Issuer:    "reef-1",
		Audience:  "reef",
		IssuedAt:  issued,
		NotBefore: issued,
		ExpiresAt: issued.Add(time.Hour),
	}
}

// Returns a key that is valid for a day from notBefore.
func newKey(t *testing.T, from time.Time) *sign.Key {
	t.Helper()
	key, err := sign.Generate(1, from, 24*time.Hour, nil)
	require.NoError(t, err, "expected a signing key to be generated")
	return key
}

// Returns a key lookup that finds the keys by ID, and nil for any other ID.
func lookup(keys ...*sign.Key) token.KeyFunc {
	return func(id ulid.ULID) (*sign.Key, error) {
		for _, key := range keys {
			if key.ID == id {
				return key, nil
			}
		}
		return nil, nil
	}
}

// Splits a compact token into its header, claims, and signature segments.
func split(t *testing.T, compact string) []string {
	t.Helper()
	parts := strings.Split(compact, ".")
	require.Len(t, parts, 3, "expected a compact token with three segments")
	return parts
}

// Re-encodes a JSON object segment after changing one of its fields.
func rewrite(t *testing.T, segment string, field string, value any) string {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	require.NoError(t, err, "expected the segment to decode")

	var object map[string]any
	require.NoError(t, json.Unmarshal(raw, &object), "expected the segment to be a JSON object")
	object[field] = value

	data, err := json.Marshal(object)
	require.NoError(t, err, "expected the segment to encode")
	return base64.RawURLEncoding.EncodeToString(data)
}

func TestRoundTrip(t *testing.T) {
	key := newKey(t, notBefore)
	issued := notBefore.Add(10 * time.Minute)
	claims := claimsAt(issued)

	compact, err := token.Sign(key, claims)
	require.NoError(t, err, "expected a token to be signed")
	require.Len(t, split(t, compact), 3, "expected a compact token")

	verified, err := token.Verify(lookup(key), compact, issued.Add(time.Minute))
	require.NoError(t, err, "expected the token to verify")
	require.Equal(t, claims, verified, "expected the verified claims to equal the claims that were signed")
}

func TestVerifyRejects(t *testing.T) {
	key := newKey(t, notBefore)
	issued := notBefore.Add(10 * time.Minute)
	compact, err := token.Sign(key, claimsAt(issued))
	require.NoError(t, err, "expected a token to be signed")
	parts := split(t, compact)

	// A valid time for the token, used unless a case changes it.
	now := issued.Add(time.Minute)

	testCases := []struct {
		name   string
		token  func(t *testing.T) string
		lookup token.KeyFunc
		now    time.Time
		err    error
	}{
		{
			name: "ChangedClaim",
			token: func(t *testing.T) string {
				return parts[0] + "." + rewrite(t, parts[1], "sub", "01ARZ3NDEKTSV4RRFFQ69G5FAV") + "." + parts[2]
			},
			lookup: lookup(key),
			now:    now,
			err:    token.ErrSignature,
		},
		{
			name: "ChangedSignature",
			token: func(t *testing.T) string {
				sig, err := base64.RawURLEncoding.DecodeString(parts[2])
				require.NoError(t, err, "expected the signature to decode")
				sig[0] ^= 0xff
				return parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sig)
			},
			lookup: lookup(key),
			now:    now,
			err:    token.ErrSignature,
		},
		{
			name:   "UnknownKID",
			token:  func(t *testing.T) string { return compact },
			lookup: lookup(),
			now:    now,
			err:    token.ErrUnknownKey,
		},
		{
			name: "OtherAlgorithmInHeader",
			token: func(t *testing.T) string {
				return rewrite(t, parts[0], "alg", "HS256") + "." + parts[1] + "." + parts[2]
			},
			lookup: lookup(key),
			now:    now,
			err:    token.ErrAlgorithm,
		},
		{
			name: "NoneAlgorithmInHeader",
			token: func(t *testing.T) string {
				return rewrite(t, parts[0], "alg", "none") + "." + parts[1] + "." + parts[2]
			},
			lookup: lookup(key),
			now:    now,
			err:    token.ErrAlgorithm,
		},
		{
			name:  "OtherAlgorithmOfKey",
			token: func(t *testing.T) string { return compact },
			lookup: func(id ulid.ULID) (*sign.Key, error) {
				// The record of the key says another algorithm, which decides verification.
				other := *key
				other.Algorithm = "ML-DSA-65"
				return &other, nil
			},
			now: now,
			err: token.ErrAlgorithm,
		},
		{
			name:   "Expired",
			token:  func(t *testing.T) string { return compact },
			lookup: lookup(key),
			now:    issued.Add(time.Hour + 2*time.Minute),
			err:    token.ErrExpired,
		},
		{
			name:   "NotYetValid",
			token:  func(t *testing.T) string { return compact },
			lookup: lookup(key),
			now:    issued.Add(-2 * time.Minute),
			err:    token.ErrNotYetValid,
		},
		{
			name:   "KeyNotValidAtIssue",
			token:  func(t *testing.T) string { return compact },
			lookup: lookup(newKeyAfter(t, issued.Add(time.Hour), key)),
			now:    now,
			err:    token.ErrKeyNotValid,
		},
		{
			name:   "MalformedSegments",
			token:  func(t *testing.T) string { return parts[0] + "." + parts[1] },
			lookup: lookup(key),
			now:    now,
			err:    token.ErrMalformed,
		},
		{
			name:   "MalformedHeaderEncoding",
			token:  func(t *testing.T) string { return "!!!." + parts[1] + "." + parts[2] },
			lookup: lookup(key),
			now:    now,
			err:    token.ErrMalformed,
		},
		{
			name: "MalformedKID",
			token: func(t *testing.T) string {
				return rewrite(t, parts[0], "kid", "not-a-ulid") + "." + parts[1] + "." + parts[2]
			},
			lookup: lookup(key),
			now:    now,
			err:    token.ErrMalformed,
		},
		{
			name: "WrongTyp",
			token: func(t *testing.T) string {
				return rewrite(t, parts[0], "typ", "at+jwt") + "." + parts[1] + "." + parts[2]
			},
			lookup: lookup(key),
			now:    now,
			err:    token.ErrMalformed,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := token.Verify(tc.lookup, tc.token(t), tc.now)
			require.ErrorIs(t, err, tc.err, "expected the token to be rejected with the reason")
		})
	}
}

// Returns a key that becomes valid at the time, for a test where the key of a token was
// not valid when the token was issued. The lookup returns it for the ID of the other key.
func newKeyAfter(t *testing.T, from time.Time, other *sign.Key) *sign.Key {
	t.Helper()
	later := *other
	later.NotBefore = from
	later.NotAfter = from.Add(24 * time.Hour)
	return &later
}

func TestClockSkew(t *testing.T) {
	key := newKey(t, notBefore)
	issued := notBefore.Add(10 * time.Minute)
	compact, err := token.Sign(key, claimsAt(issued))
	require.NoError(t, err, "expected a token to be signed")

	testCases := []struct {
		name string
		now  time.Time
		err  error
	}{
		{"JustBeforeNotBeforeWithinSkew", issued.Add(-30 * time.Second), nil},
		{"JustAfterExpiryWithinSkew", issued.Add(time.Hour + 30*time.Second), nil},
		{"BeyondSkewBeforeNotBefore", issued.Add(-2 * time.Minute), token.ErrNotYetValid},
		{"BeyondSkewAfterExpiry", issued.Add(time.Hour + 2*time.Minute), token.ErrExpired},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := token.Verify(lookup(key), compact, tc.now)
			if tc.err == nil {
				require.NoError(t, err, "expected a time within the clock skew to be accepted")
				return
			}
			require.ErrorIs(t, err, tc.err, "expected a time beyond the clock skew to be rejected")
		})
	}
}

func TestSignRejectsWrongAlgorithm(t *testing.T) {
	key := newKey(t, notBefore)
	other := *key
	other.Algorithm = "ML-DSA-65"

	_, err := token.Sign(&other, claimsAt(notBefore))
	require.ErrorIs(t, err, token.ErrAlgorithm, "expected a key of another algorithm not to sign a token")
}

func TestTextMethods(t *testing.T) {
	key := newKey(t, notBefore)
	claims := claimsAt(notBefore.Add(time.Minute))
	header := token.Header{Alg: sign.Algorithm, Typ: "JWT", KID: key.ID.String()}

	t.Run("Header", func(t *testing.T) {
		text, err := header.MarshalText()
		require.NoError(t, err, "expected the header to marshal")

		appended, err := header.AppendText([]byte("prefix."))
		require.NoError(t, err, "expected the header to append")
		require.Equal(t, "prefix."+string(text), string(appended), "expected append to keep the prefix and match marshal")

		var decoded token.Header
		require.NoError(t, decoded.UnmarshalText(text), "expected the header to unmarshal")
		require.Equal(t, header, decoded, "expected the header to round trip")
	})

	t.Run("Claims", func(t *testing.T) {
		text, err := claims.MarshalText()
		require.NoError(t, err, "expected the claims to marshal")

		appended, err := claims.AppendText([]byte("prefix."))
		require.NoError(t, err, "expected the claims to append")
		require.Equal(t, "prefix."+string(text), string(appended), "expected append to keep the prefix and match marshal")

		var decoded token.Claims
		require.NoError(t, decoded.UnmarshalText(text), "expected the claims to unmarshal")
		require.Equal(t, claims, decoded, "expected the claims to round trip")
	})

	t.Run("Signature", func(t *testing.T) {
		signature := token.Signature{0xfb, 0xff, 0x01, 0x02}
		text, err := signature.MarshalText()
		require.NoError(t, err, "expected the signature to marshal")
		require.Equal(t, "-_8BAg", string(text), "expected unpadded base64url")

		appended, err := signature.AppendText([]byte("prefix."))
		require.NoError(t, err, "expected the signature to append")
		require.Equal(t, "prefix.-_8BAg", string(appended), "expected append to keep the prefix")

		var decoded token.Signature
		require.NoError(t, decoded.UnmarshalText(text), "expected the signature to unmarshal")
		require.Equal(t, signature, decoded, "expected the signature to round trip")
		require.Error(t, decoded.UnmarshalText([]byte("!!!")), "expected invalid base64 to be rejected")
	})
}

func TestAllocations(t *testing.T) {
	key := newKey(t, notBefore)
	issued := notBefore.Add(10 * time.Minute)
	claims := claimsAt(issued)
	find := lookup(key)

	compact, err := token.Sign(key, claims)
	require.NoError(t, err, "expected a token to be signed")

	// Allocations are not exact under the race detector, so this is a ceiling that
	// catches a regression to per-segment buffers rather than an exact count.
	signAllocs := testing.AllocsPerRun(20, func() { _, _ = token.Sign(key, claims) })
	verifyAllocs := testing.AllocsPerRun(20, func() { _, _ = token.Verify(find, compact, issued) })
	t.Logf("allocations per run: sign=%v verify=%v", signAllocs, verifyAllocs)
	require.LessOrEqual(t, signAllocs, 20.0, "expected signing to stay within its allocation budget")
	require.LessOrEqual(t, verifyAllocs, 20.0, "expected verification to stay within its allocation budget")
}
