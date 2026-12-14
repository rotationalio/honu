package metadata

import (
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"go.rtnl.ai/honu/pkg/lani"
)

//go:generate msgp

//===========================================================================
// Encryption
//===========================================================================

type EncryptionAlgorithm uint8

const (
	Plaintext EncryptionAlgorithm = iota
	AES256_GCM
	AES192_GCM
	AES128_GCM
	HMAC_SHA256
	RSA_OAEP_SHA512
)

type Encryption struct {
	PublicKeyID         string              `json:"public_key_id,omitempty" msg:"public_key_id,omitempty"`
	EncryptionKey       []byte              `json:"encryption_key,omitempty" msg:"encryption_key,omitempty"`
	HMACSecret          []byte              `json:"hmac_secret,omitempty" msg:"hmac_secret,omitempty"`
	Signature           []byte              `json:"signature,omitempty" msg:"signature,omitempty"`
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

func ParseEncryptionAlgorithm(s string) (EncryptionAlgorithm, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	switch s {
	case "PLAINTEXT":
		return Plaintext, nil
	case "AES256_GCM":
		return AES256_GCM, nil
	case "AES192_GCM":
		return AES192_GCM, nil
	case "AES128_GCM":
		return AES128_GCM, nil
	case "HMAC_SHA256":
		return HMAC_SHA256, nil
	case "RSA_OAEP_SHA512":
		return RSA_OAEP_SHA512, nil
	default:
		return 0, fmt.Errorf("%q is not a valid encryption algorithm", s)
	}
}

func (ea EncryptionAlgorithm) String() string {
	switch ea {
	case Plaintext:
		return "PLAINTEXT"
	case AES256_GCM:
		return "AES256_GCM"
	case AES192_GCM:
		return "AES192_GCM"
	case AES128_GCM:
		return "AES128_GCM"
	case HMAC_SHA256:
		return "HMAC_SHA256"
	case RSA_OAEP_SHA512:
		return "RSA_OAEP_SHA512"
	default:
		return "UNKNOWN"
	}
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
