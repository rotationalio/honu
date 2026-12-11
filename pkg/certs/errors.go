package certs

import "errors"

var (
	ErrNoCertificates    = errors.New("certificate chain must begin with the leaf certificate")
	ErrIncompleteChain   = errors.New("certificate chain must contain the leaf certificate and the root CA certificate")
	ErrUnexpectedBlock   = errors.New("unexpected PEM block in certificate chain")
	ErrBlockAfterKey     = errors.New("private key must be the last PEM block in the certificate chain")
	ErrMissingKey        = errors.New("certificate chain must end with the private key of the leaf certificate")
	ErrChainOrder        = errors.New("each certificate in the chain must be signed by the certificate after it")
	ErrRootNotSelfSigned = errors.New("last certificate in the chain must be a self-signed root CA certificate")
	ErrLeafIsCA          = errors.New("first certificate in the chain must be a leaf certificate, not a CA")
	ErrUnsupportedKey    = errors.New("private key must be an RSA, ECDSA, or Ed25519 key")
	ErrKeyMismatch       = errors.New("private key does not match the leaf certificate")
	ErrUnparseableCert   = errors.New("could not parse certificate in chain")
	ErrUnparseableKey    = errors.New("could not parse private key in chain")
	ErrExpired           = errors.New("certificate in chain has expired")
	ErrNotYetValid       = errors.New("certificate in chain is not valid yet")
	ErrLeafUsage         = errors.New("leaf certificate must be valid for both server and client authentication")
	ErrChainUsage        = errors.New("certificate chain must allow both server and client authentication")
)
