package metadata

import (
	"encoding"
	"encoding/json"
	"io"
	"strings"

	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
)

//go:generate msgp

//===========================================================================
// Encryption
//===========================================================================

// Bytes is binary data, such as a key or a signature.
type Bytes []byte

// IsZero reports whether there are no bytes. msgp calls it for fields tagged
// omitzero, so that empty data is omitted, as it is in JSON.
func (b Bytes) IsZero() bool {
	return len(b) == 0
}

// EncryptionAlgorithm names the algorithm a client used for one of the three roles
// of an Encryption: sealing the data key with a public key, encrypting the document
// with the data key, or signing the document. The code of each algorithm is in the
// range of its role, so the role can be read from the code: sealing algorithms are
// 1-100, encryption algorithms are 101-200, and signature algorithms are 201-255.
// Plaintext (0) means no algorithm and is valid in every role.
type EncryptionAlgorithm uint8

// Code ranges of the roles of an EncryptionAlgorithm.
const (
	minSealing    EncryptionAlgorithm = 1
	maxSealing    EncryptionAlgorithm = 100
	minEncryption EncryptionAlgorithm = 101
	maxEncryption EncryptionAlgorithm = 200
	minSignature  EncryptionAlgorithm = 201
	maxSignature  EncryptionAlgorithm = 255
)

const (
	Plaintext EncryptionAlgorithm = 0
)

// Sealing algorithms wrap the data key with a public key. The HPKE (RFC 9180)
// algorithms are named by their KEM; each uses AES-256-GCM as its AEAD, with
// HKDF-SHA256 as its KDF, or HKDF-SHA384 for the P-384 and ML-KEM-1024 KEMs.
const (
	RSA_OAEP_SHA256      EncryptionAlgorithm = 1  // RSA-OAEP with SHA-256
	RSA_OAEP_SHA512      EncryptionAlgorithm = 2  // RSA-OAEP with SHA-512
	HPKE_X25519          EncryptionAlgorithm = 3  // HPKE with DHKEM(X25519)
	HPKE_P256            EncryptionAlgorithm = 4  // HPKE with DHKEM(P-256)
	HPKE_P384            EncryptionAlgorithm = 5  // HPKE with DHKEM(P-384)
	HPKE_MLKEM768_X25519 EncryptionAlgorithm = 6  // HPKE with the hybrid post-quantum ML-KEM-768 and X25519 KEM (X-Wing)
	HPKE_MLKEM768_P256   EncryptionAlgorithm = 7  // HPKE with the hybrid post-quantum ML-KEM-768 and P-256 KEM
	HPKE_MLKEM1024_P384  EncryptionAlgorithm = 8  // HPKE with the hybrid post-quantum ML-KEM-1024 and P-384 KEM
	HPKE_MLKEM768        EncryptionAlgorithm = 9  // HPKE with the post-quantum ML-KEM-768 KEM
	HPKE_MLKEM1024       EncryptionAlgorithm = 10 // HPKE with the post-quantum ML-KEM-1024 KEM
)

// Encryption algorithms encrypt the document with the data key.
const (
	AES256_GCM         EncryptionAlgorithm = 101 // AES-256 in GCM mode
	AES192_GCM         EncryptionAlgorithm = 102 // AES-192 in GCM mode
	AES128_GCM         EncryptionAlgorithm = 103 // AES-128 in GCM mode
	CHACHA20_POLY1305  EncryptionAlgorithm = 104 // ChaCha20-Poly1305 (RFC 8439)
	XCHACHA20_POLY1305 EncryptionAlgorithm = 105 // XChaCha20-Poly1305, with a 192-bit nonce
)

// Signature algorithms sign or authenticate the document.
const (
	HMAC_SHA256       EncryptionAlgorithm = 201 // HMAC with SHA-256
	HMAC_SHA512       EncryptionAlgorithm = 202 // HMAC with SHA-512
	ED25519           EncryptionAlgorithm = 203 // Ed25519
	ECDSA_P256_SHA256 EncryptionAlgorithm = 204 // ECDSA on P-256 with SHA-256
	ECDSA_P384_SHA384 EncryptionAlgorithm = 205 // ECDSA on P-384 with SHA-384
	RSA_PSS_SHA256    EncryptionAlgorithm = 206 // RSA-PSS with SHA-256
	ML_DSA_44         EncryptionAlgorithm = 207 // post-quantum ML-DSA-44 (FIPS 204)
	ML_DSA_65         EncryptionAlgorithm = 208 // post-quantum ML-DSA-65 (FIPS 204)
	ML_DSA_87         EncryptionAlgorithm = 209 // post-quantum ML-DSA-87 (FIPS 204)
)

var encryptionAlgorithmNames = map[EncryptionAlgorithm]string{
	Plaintext:            "PLAINTEXT",
	RSA_OAEP_SHA256:      "RSA_OAEP_SHA256",
	RSA_OAEP_SHA512:      "RSA_OAEP_SHA512",
	HPKE_X25519:          "HPKE_X25519",
	HPKE_P256:            "HPKE_P256",
	HPKE_P384:            "HPKE_P384",
	HPKE_MLKEM768_X25519: "HPKE_MLKEM768_X25519",
	HPKE_MLKEM768_P256:   "HPKE_MLKEM768_P256",
	HPKE_MLKEM1024_P384:  "HPKE_MLKEM1024_P384",
	HPKE_MLKEM768:        "HPKE_MLKEM768",
	HPKE_MLKEM1024:       "HPKE_MLKEM1024",
	AES256_GCM:           "AES256_GCM",
	AES192_GCM:           "AES192_GCM",
	AES128_GCM:           "AES128_GCM",
	CHACHA20_POLY1305:    "CHACHA20_POLY1305",
	XCHACHA20_POLY1305:   "XCHACHA20_POLY1305",
	HMAC_SHA256:          "HMAC_SHA256",
	HMAC_SHA512:          "HMAC_SHA512",
	ED25519:              "ED25519",
	ECDSA_P256_SHA256:    "ECDSA_P256_SHA256",
	ECDSA_P384_SHA384:    "ECDSA_P384_SHA384",
	RSA_PSS_SHA256:       "RSA_PSS_SHA256",
	ML_DSA_44:            "ML_DSA_44",
	ML_DSA_65:            "ML_DSA_65",
	ML_DSA_87:            "ML_DSA_87",
}

type Encryption struct {
	PublicKeyID         string              `json:"public_key_id,omitempty" msg:"public_key_id,omitempty"`
	EncryptionKey       Bytes               `json:"encryption_key,omitempty" msg:"encryption_key,omitzero"`
	HMACSecret          Bytes               `json:"hmac_secret,omitempty" msg:"hmac_secret,omitzero"`
	Signature           Bytes               `json:"signature,omitempty" msg:"signature,omitzero"`
	SealingAlgorithm    EncryptionAlgorithm `json:"sealing_algorithm,omitempty" msg:"sealing_algorithm,omitempty"`
	EncryptionAlgorithm EncryptionAlgorithm `json:"encryption_algorithm" msg:"encryption_algorithm"`
	SignatureAlgorithm  EncryptionAlgorithm `json:"signature_algorithm,omitempty" msg:"signature_algorithm,omitempty"`
}

var (
	_ lani.Encodable             = (*Encryption)(nil)
	_ lani.Decodable             = (*Encryption)(nil)
	_ encoding.BinaryMarshaler   = (*Encryption)(nil)
	_ encoding.BinaryUnmarshaler = (*Encryption)(nil)
	_ io.WriterTo                = (*Encryption)(nil)
	_ io.ReaderFrom              = (*Encryption)(nil)
)

func (o *Encryption) Size() (s int) {
	s += sizeBytes(len(o.PublicKeyID))
	s += sizeBytes(len(o.EncryptionKey))
	s += sizeBytes(len(o.HMACSecret))
	s += sizeBytes(len(o.Signature))
	s += 3 // SealingAlgorithm, EncryptionAlgorithm, SignatureAlgorithm (uint8)
	return
}

func (o *Encryption) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeString(o.PublicKeyID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.Encode(o.EncryptionKey); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.Encode(o.HMACSecret); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.Encode(o.Signature); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(uint8(o.SealingAlgorithm)); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(uint8(o.EncryptionAlgorithm)); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint8(uint8(o.SignatureAlgorithm)); err != nil {
		return n + m, err
	}
	n += m

	return
}

func (o *Encryption) Decode(d *lani.Decoder) (err error) {
	if o.PublicKeyID, err = d.DecodeString(); err != nil {
		return err
	}

	if o.EncryptionKey, err = d.Decode(); err != nil {
		return err
	}

	if o.HMACSecret, err = d.Decode(); err != nil {
		return err
	}

	if o.Signature, err = d.Decode(); err != nil {
		return err
	}

	var a uint8
	if a, err = d.DecodeUint8(); err != nil {
		return err
	}
	o.SealingAlgorithm = EncryptionAlgorithm(a)

	if a, err = d.DecodeUint8(); err != nil {
		return err
	}
	o.EncryptionAlgorithm = EncryptionAlgorithm(a)

	if a, err = d.DecodeUint8(); err != nil {
		return err
	}
	o.SignatureAlgorithm = EncryptionAlgorithm(a)

	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler using lani.Marshal.
func (o *Encryption) MarshalBinary() ([]byte, error) {
	return lani.Marshal(o)
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler using lani.Unmarshal.
func (o *Encryption) UnmarshalBinary(data []byte) error {
	return lani.Unmarshal(data, o)
}

// WriteTo implements io.WriterTo by writing a lani frame to w using lani.WriteTo.
func (o *Encryption) WriteTo(w io.Writer) (int64, error) {
	return lani.WriteTo(w, o)
}

// ReadFrom implements io.ReaderFrom by reading a lani frame from r using lani.ReadFrom.
func (o *Encryption) ReadFrom(r io.Reader) (int64, error) {
	return lani.ReadFrom(r, o)
}

// Validate returns ValidationErrors that list every algorithm field of the encryption
// that holds an unknown algorithm or an algorithm for another role, such as a signature
// algorithm in sealing_algorithm. PLAINTEXT is valid in every field. errors.Is reports
// ErrSealingAlgorithm, ErrEncryptionAlgorithm, and ErrSignatureAlgorithm.
func (o *Encryption) Validate() error {
	return errors.ValidationError(nil, o.validate()...)
}

// Returns the field errors of the encryption, named by the fields of the encryption.
func (o *Encryption) validate() (fields []*errors.FieldError) {
	if o.SealingAlgorithm != Plaintext && !o.SealingAlgorithm.IsSealing() {
		fields = append(fields, errors.InvalidField("sealing_algorithm", errors.ErrSealingAlgorithm))
	}

	if o.EncryptionAlgorithm != Plaintext && !o.EncryptionAlgorithm.IsEncryption() {
		fields = append(fields, errors.InvalidField("encryption_algorithm", errors.ErrEncryptionAlgorithm))
	}

	if o.SignatureAlgorithm != Plaintext && !o.SignatureAlgorithm.IsSignature() {
		fields = append(fields, errors.InvalidField("signature_algorithm", errors.ErrSignatureAlgorithm))
	}
	return fields
}

// IsSealing reports whether the algorithm is a known sealing algorithm.
func (ea EncryptionAlgorithm) IsSealing() bool {
	return ea.known() && ea >= minSealing && ea <= maxSealing
}

// IsEncryption reports whether the algorithm is a known encryption algorithm.
func (ea EncryptionAlgorithm) IsEncryption() bool {
	return ea.known() && ea >= minEncryption && ea <= maxEncryption
}

// IsSignature reports whether the algorithm is a known signature algorithm.
func (ea EncryptionAlgorithm) IsSignature() bool {
	return ea.known() && ea >= minSignature && ea <= maxSignature
}

func (ea EncryptionAlgorithm) known() bool {
	_, ok := encryptionAlgorithmNames[ea]
	return ok
}

// ParseEncryptionAlgorithm parses the name of an encryption algorithm, ignoring case
// and surrounding space. ErrUnknownEncryptionAlgorithm is returned if the name is not
// an encryption algorithm.
func ParseEncryptionAlgorithm(s string) (EncryptionAlgorithm, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	for alg, name := range encryptionAlgorithmNames {
		if s == name {
			return alg, nil
		}
	}
	return Plaintext, errors.Fmt("%w: %q", ErrUnknownEncryptionAlgorithm, s)
}

// String returns the name of the algorithm, or UNKNOWN if it is not an algorithm.
func (ea EncryptionAlgorithm) String() string {
	if name, ok := encryptionAlgorithmNames[ea]; ok {
		return name
	}
	return "UNKNOWN"
}

// MarshalJSON writes the name of the algorithm. It has a value receiver so that
// algorithms that are not addressable are also written as names rather than numbers.
func (ea EncryptionAlgorithm) MarshalJSON() ([]byte, error) {
	return json.Marshal(ea.String())
}

func (ea *EncryptionAlgorithm) UnmarshalJSON(data []byte) (err error) {
	var alg string
	if err := json.Unmarshal(data, &alg); err != nil {
		return err
	}
	if *ea, err = ParseEncryptionAlgorithm(alg); err != nil {
		return err
	}
	return nil
}

func (ea EncryptionAlgorithm) Value() uint8 {
	return uint8(ea)
}
