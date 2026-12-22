// Package token signs and verifies the tokens that clients use to authenticate. A token
// is a JWS compact serialization, base64url(header).base64url(claims).base64url(signature),
// so that standard tools can decode it. It is not a general-purpose JWT: the header is
// fixed, the algorithm comes from the signing key rather than the header, and the claims
// are the ones defined here.
//
// Verify does not check the audience. The caller checks that the audience is the one the
// request requires, since only the caller knows which database a request is for.
package token

import (
	"bytes"
	"crypto"
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/ulid"
)

// ClockSkew is the amount of clock difference that verification allows when it checks
// the not before and expiry times of a token.
const ClockSkew = time.Minute

// typ is the type in the header of every token.
const typ = "JWT"

var (
	codec = base64.RawURLEncoding
	delim = []byte{'.'}
)

// KeyFunc returns the signing key with the ID, or nil if no key has it. An error is
// returned only if the lookup itself fails.
type KeyFunc func(id ulid.ULID) (*sign.Key, error)

// Header is the protected header of a token. Its fields are fixed when a token is
// signed, and the algorithm must match the algorithm of the signing key when it is
// verified.
type Header struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	KID string `json:"kid"`
}

// headerJSON has the fields of Header without its text methods, for JSON encoding.
type headerJSON Header

// Claims are the claims of a token. The subject is the ID of the user, and the issuer is
// the name of the replica that issued it. The audience is the canonical name of the
// database the token is for, or "honu" for a management token. A permissions claim is
// reserved for permissions, which are not yet enforced.
type Claims struct {
	Subject   string
	Issuer    string
	Audience  string
	IssuedAt  time.Time
	NotBefore time.Time
	ExpiresAt time.Time
}

// wireClaims is the JSON form of the claims, with times as NumericDate seconds.
type wireClaims struct {
	Subject   string `json:"sub"`
	Issuer    string `json:"iss"`
	Audience  string `json:"aud"`
	IssuedAt  int64  `json:"iat"`
	NotBefore int64  `json:"nbf"`
	ExpiresAt int64  `json:"exp"`
}

// Signature is the raw signature of a token. Its text form is unpadded base64url.
type Signature []byte

// signatureSize is the size of an ML-DSA-44 signature (FIPS 204). It sizes the scratch
// space that Verify decodes the signature into, and the buffer that Sign builds a token
// in, so that neither has to grow; a larger signature is still handled, but allocates.
const signatureSize = 2420

// tokenSize is the capacity of the buffer that Sign builds a token in: the base64url
// signature plus room for the encoded header, claims, and delimiters.
const tokenSize = signatureSize*4/3 + 4 + 1024

// Sign returns the compact serialization of a token with the claims, signed with the
// key. The key must hold its seed, so it must be the key that created the record or one
// whose seed file has been read. The key is not checked for validity: the caller issues
// tokens only with a key that is valid when they are issued.
func Sign(key *sign.Key, claims Claims) (_ string, err error) {
	if key.Algorithm != sign.Algorithm {
		return "", ErrAlgorithm
	}

	var signer *mldsa.PrivateKey
	if signer, err = key.Signer(); err != nil {
		return "", err
	}

	header := Header{Alg: sign.Algorithm, Typ: typ, KID: key.ID.String()}

	// The token is built in a single buffer, which is also the message that is signed:
	// the signing input is the encoded header and claims without the signature.
	input := make([]byte, 0, tokenSize)
	if input, err = header.AppendText(input); err != nil {
		return "", fmt.Errorf("could not encode header: %w", err)
	}

	input = append(input, delim...)
	if input, err = claims.AppendText(input); err != nil {
		return "", fmt.Errorf("could not encode claims: %w", err)
	}

	var signature Signature
	if signature, err = signer.Sign(nil, input, crypto.Hash(0)); err != nil {
		return "", fmt.Errorf("could not sign the token: %w", err)
	}

	input = append(input, delim...)
	if input, err = signature.AppendText(input); err != nil {
		return "", fmt.Errorf("could not encode the token with signature: %w", err)
	}

	// This conversion is the one remaining copy of the token.
	return string(input), nil
}

// Verify checks a compact token at the time and returns its claims. The signature is
// checked before the claims are read, and the claims are not used unless it verifies.
//
// The key of the token is found by its ID with the lookup. The token is rejected if its
// header is not a fixed-form ML-DSA-44 header, if the key is unknown or does not use
// ML-DSA-44, if the signature does not verify, if the key was not valid when the token was
// issued, or if the time is outside the not before and expiry times, allowing ClockSkew.
func Verify(lookup KeyFunc, compact string, now time.Time) (_ Claims, err error) {
	// The token is copied to bytes once and then sliced: the segments are views into buf
	// and the signing input is buf up to the last delimiter.
	buf := []byte(compact)
	first, last := bytes.IndexByte(buf, '.'), bytes.LastIndexByte(buf, '.')
	if first < 0 || first == last || bytes.IndexByte(buf[first+1:last], '.') >= 0 {
		return Claims{}, ErrMalformed
	}

	headerText, claimsText, signatureText := buf[:first], buf[first+1:last], buf[last+1:]

	var header Header
	if err = header.UnmarshalText(headerText); err != nil {
		return Claims{}, ErrMalformed
	}

	// The algorithm in the header is only checked against the one this package signs
	// with. The algorithm of the key decides how the signature is verified.
	if header.Alg != sign.Algorithm {
		return Claims{}, ErrAlgorithm
	}

	if header.Typ != typ {
		return Claims{}, ErrMalformed
	}

	var id ulid.ULID
	if id, err = ulid.Parse(header.KID); err != nil {
		return Claims{}, ErrMalformed
	}

	var key *sign.Key
	if key, err = lookup(id); err != nil {
		return Claims{}, fmt.Errorf("could not look up the signing key of the token: %w", err)
	}

	if key == nil {
		return Claims{}, ErrUnknownKey
	}

	if key.Algorithm != sign.Algorithm {
		return Claims{}, ErrAlgorithm
	}

	// Decode the signature into stack scratch space so it does not allocate.
	var scratch [signatureSize]byte
	signature := Signature(scratch[:0])
	if err = signature.UnmarshalText(signatureText); err != nil {
		return Claims{}, ErrMalformed
	}

	var public *mldsa.PublicKey
	if public, err = mldsa.NewPublicKey(mldsa.MLDSA44(), key.Public); err != nil {
		return Claims{}, fmt.Errorf("could not parse the public key of the signing key: %w", err)
	}

	if err = mldsa.Verify(public, buf[:last], signature, nil); err != nil {
		return Claims{}, ErrSignature
	}

	claims := Claims{}
	if err = claims.UnmarshalText(claimsText); err != nil {
		return Claims{}, ErrMalformed
	}

	if !key.Valid(claims.IssuedAt) {
		return Claims{}, ErrKeyNotValid
	}

	if now.Add(ClockSkew).Before(claims.NotBefore) {
		return Claims{}, ErrNotYetValid
	}

	if !now.Add(-ClockSkew).Before(claims.ExpiresAt) {
		return Claims{}, ErrExpired
	}
	return claims, nil
}

//===========================================================================
// Header Methods
//===========================================================================

// MarshalText returns the base64url encoded JSON data.
func (h Header) MarshalText() ([]byte, error) {
	return h.AppendText(nil)
}

// AppendText appends the base64url encoded JSON data to buf.
func (h Header) AppendText(buf []byte) (_ []byte, err error) {
	var data []byte
	// Header has text methods, so it is marshaled as an alias without them; otherwise
	// json.Marshal would call AppendText again and recurse without end.
	if data, err = json.Marshal(headerJSON(h)); err != nil {
		return nil, err
	}
	return codec.AppendEncode(buf, data), nil
}

// UnmarshalText decodes the base64url encoded JSON data into the struct.
func (h *Header) UnmarshalText(data []byte) (err error) {
	var decoded []byte
	if decoded, err = codec.AppendDecode(nil, data); err != nil {
		return err
	}
	return json.Unmarshal(decoded, (*headerJSON)(h))
}

//===========================================================================
// Claims Methods
//===========================================================================

// MarshalText returns the base64url encoded JSON data.
func (c Claims) MarshalText() ([]byte, error) {
	return c.AppendText(nil)
}

// AppendText appends the base64url encoded JSON data to buf.
func (c Claims) AppendText(buf []byte) (_ []byte, err error) {
	var data []byte
	if data, err = c.MarshalJSON(); err != nil {
		return nil, err
	}
	return codec.AppendEncode(buf, data), nil
}

// UnmarshalText decodes the base64url encoded JSON data into the struct.
func (c *Claims) UnmarshalText(data []byte) (err error) {
	var decoded []byte
	if decoded, err = codec.AppendDecode(nil, data); err != nil {
		return err
	}
	return c.UnmarshalJSON(decoded)
}

// MarshalJSON encodes the claims with the times as NumericDate seconds.
func (c Claims) MarshalJSON() (data []byte, err error) {
	return json.Marshal(wireClaims{
		Subject:   c.Subject,
		Issuer:    c.Issuer,
		Audience:  c.Audience,
		IssuedAt:  c.IssuedAt.Unix(),
		NotBefore: c.NotBefore.Unix(),
		ExpiresAt: c.ExpiresAt.Unix(),
	})
}

// UnmarshalJSON decodes claims with the times as NumericDate seconds.
func (c *Claims) UnmarshalJSON(data []byte) (err error) {
	var wire wireClaims
	if err = json.Unmarshal(data, &wire); err != nil {
		return err
	}

	c.Subject = wire.Subject
	c.Issuer = wire.Issuer
	c.Audience = wire.Audience
	c.IssuedAt = time.Unix(wire.IssuedAt, 0).UTC()
	c.NotBefore = time.Unix(wire.NotBefore, 0).UTC()
	c.ExpiresAt = time.Unix(wire.ExpiresAt, 0).UTC()
	return nil
}

//===========================================================================
// Signature Methods
//===========================================================================

// MarshalText returns the base64url encoded signature.
func (s Signature) MarshalText() ([]byte, error) {
	return s.AppendText(nil)
}

// AppendText appends the base64url encoded signature to buf.
func (s Signature) AppendText(buf []byte) ([]byte, error) {
	return codec.AppendEncode(buf, s), nil
}

// UnmarshalText decodes the base64url encoded signature, reusing the capacity of the
// signature if it is large enough.
func (s *Signature) UnmarshalText(data []byte) (err error) {
	var decoded []byte
	if decoded, err = codec.AppendDecode((*s)[:0], data); err != nil {
		return err
	}
	*s = decoded
	return nil
}
