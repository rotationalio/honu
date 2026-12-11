// Package certs loads the certificate chain and private key that a replica uses for
// TLS from a single PEM file.
//
// The PEM blocks in the file must be in this order, with nothing after the key:
//
//  1. the leaf certificate of the replica
//  2. zero or more intermediate CA certificates, each one the issuer of the one before
//  3. the self-signed root CA certificate
//  4. the private key of the leaf certificate
//
// Text outside of the PEM blocks, such as the subject and issuer lines that openssl
// writes, is ignored.
//
// A replica serves requests and connects to its peers with the same certificate, so
// the leaf must be valid for both server and client authentication.
package certs

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"slices"
	"time"
)

// PEM block types for certificates and the supported encodings of private keys.
const (
	BlockCertificate   = "CERTIFICATE"
	BlockPrivateKey    = "PRIVATE KEY"     // PKCS #8
	BlockECPrivateKey  = "EC PRIVATE KEY"  // SEC 1
	BlockRSAPrivateKey = "RSA PRIVATE KEY" // PKCS #1
)

// Chain is a certificate chain from the leaf certificate to the root CA certificate,
// with the private key of the leaf certificate. Load and Parse check that each
// certificate is signed by the one after it and that the key matches the leaf.
type Chain struct {
	Leaf          *x509.Certificate
	Intermediates []*x509.Certificate // ordered from the issuer of the leaf to the root
	Root          *x509.Certificate
	Key           crypto.Signer
}

// Load reads and parses the certificate chain PEM file at path.
func Load(path string) (*Chain, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("could not read certificate chain: %w", err)
	}
	return Parse(data)
}

// Parse parses a certificate chain from PEM data. It returns an error if the blocks
// are not in the order described in the package documentation, if the chain is
// incomplete or not signed in order, if any certificate is expired or not yet valid,
// if the key does not match the leaf, or if the chain cannot be used for both server
// and client authentication.
func Parse(data []byte) (_ *Chain, err error) {
	var (
		certs []*x509.Certificate
		key   crypto.Signer
		block *pem.Block
	)

	for {
		if block, data = pem.Decode(data); block == nil {
			break
		}

		if key != nil {
			return nil, ErrBlockAfterKey
		}

		switch block.Type {
		case BlockCertificate:
			var cert *x509.Certificate
			if cert, err = x509.ParseCertificate(block.Bytes); err != nil {
				return nil, fmt.Errorf("%w (block %d): %w", ErrUnparseableCert, len(certs)+1, err)
			}
			certs = append(certs, cert)
		case BlockPrivateKey, BlockECPrivateKey, BlockRSAPrivateKey:
			if len(certs) == 0 {
				return nil, ErrNoCertificates
			}
			if key, err = parseKey(block); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("%w: %q", ErrUnexpectedBlock, block.Type)
		}
	}

	switch {
	case len(certs) == 0:
		return nil, ErrNoCertificates
	case key == nil:
		return nil, ErrMissingKey
	case len(certs) < 2:
		return nil, ErrIncompleteChain
	}

	chain := &Chain{
		Leaf:          certs[0],
		Intermediates: certs[1 : len(certs)-1],
		Root:          certs[len(certs)-1],
		Key:           key,
	}

	if err = chain.verify(); err != nil {
		return nil, err
	}
	return chain, nil
}

// Checks that the leaf is not a CA, that each certificate is signed by the one after
// it, that the root is self-signed, that every certificate is valid now, that the key
// matches the leaf, and that the chain can be used for server and client
// authentication.
func (c *Chain) verify() (err error) {
	if err = c.verifyOrder(); err != nil {
		return err
	}

	if err = c.verifyValidity(time.Now()); err != nil {
		return err
	}

	pub, ok := c.Leaf.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !pub.Equal(c.Key.Public()) {
		return ErrKeyMismatch
	}

	return c.verifyUsage()
}

// Checks that the leaf is not a CA, that each certificate is signed by the one after
// it, and that the root is self-signed.
func (c *Chain) verifyOrder() (err error) {
	if c.Leaf.IsCA {
		return ErrLeafIsCA
	}

	// CheckSignatureFrom also checks that the parent is allowed to sign certificates.
	certs := c.certificates()
	for i := 0; i < len(certs)-1; i++ {
		if err = certs[i].CheckSignatureFrom(certs[i+1]); err != nil {
			return fmt.Errorf("%w: certificate %d is not signed by certificate %d: %w", ErrChainOrder, i+1, i+2, err)
		}
	}

	if err = c.Root.CheckSignatureFrom(c.Root); err != nil {
		return fmt.Errorf("%w: %w", ErrRootNotSelfSigned, err)
	}
	return nil
}

// Checks that every certificate in the chain is valid at the given time, so that a
// replica with an expired certificate refuses to start rather than failing every
// handshake.
func (c *Chain) verifyValidity(now time.Time) error {
	for i, cert := range c.certificates() {
		switch {
		case now.After(cert.NotAfter):
			return fmt.Errorf("%w: certificate %d (%s) expired at %s", ErrExpired, i+1, cert.Subject, cert.NotAfter.Format(time.RFC3339))
		case now.Before(cert.NotBefore):
			return fmt.Errorf("%w: certificate %d (%s) is valid from %s", ErrNotYetValid, i+1, cert.Subject, cert.NotBefore.Format(time.RFC3339))
		}
	}
	return nil
}

// A replica uses the same certificate to serve requests and to connect to its peers,
// so the leaf must list both server and client authentication in its extended key
// usage. The chain is then verified for each usage, which also rejects a CA that
// restricts the usages of the certificates that it issues.
func (c *Chain) verifyUsage() (err error) {
	if !slices.Contains(c.Leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) || !slices.Contains(c.Leaf.ExtKeyUsage, x509.ExtKeyUsageClientAuth) {
		return ErrLeafUsage
	}

	roots := x509.NewCertPool()
	roots.AddCert(c.Root)

	intermediates := x509.NewCertPool()
	for _, cert := range c.Intermediates {
		intermediates.AddCert(cert)
	}

	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
		opts := x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{usage}}
		if _, err = c.Leaf.Verify(opts); err != nil {
			return fmt.Errorf("%w: %w", ErrChainUsage, err)
		}
	}
	return nil
}

// TLSCertificate returns the certificate that the replica presents in a TLS handshake:
// the leaf and the intermediates, without the root, which the peer must already trust.
func (c *Chain) TLSCertificate() tls.Certificate {
	chain := make([][]byte, 0, len(c.Intermediates)+1)
	chain = append(chain, c.Leaf.Raw)
	for _, cert := range c.Intermediates {
		chain = append(chain, cert.Raw)
	}

	return tls.Certificate{
		Certificate: chain,
		PrivateKey:  c.Key,
		Leaf:        c.Leaf,
	}
}

// CAPool returns a pool of the root and intermediate CA certificates in the chain, to
// verify the certificates of peers issued by the same certificate authority. The
// intermediates are included so that peers that send only their leaf are verified.
func (c *Chain) CAPool() *x509.CertPool {
	pool := x509.NewCertPool()
	for _, cert := range c.certificates()[1:] {
		pool.AddCert(cert)
	}
	return pool
}

// Returns the certificates in the chain in order from the leaf to the root.
func (c *Chain) certificates() []*x509.Certificate {
	certs := make([]*x509.Certificate, 0, len(c.Intermediates)+2)
	certs = append(certs, c.Leaf)
	certs = append(certs, c.Intermediates...)
	return append(certs, c.Root)
}

// Parses a private key block in any of the supported encodings.
func parseKey(block *pem.Block) (_ crypto.Signer, err error) {
	var key any
	switch block.Type {
	case BlockPrivateKey:
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case BlockECPrivateKey:
		key, err = x509.ParseECPrivateKey(block.Bytes)
	case BlockRSAPrivateKey:
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnparseableKey, err)
	}

	switch k := key.(type) {
	case *rsa.PrivateKey:
		return k, nil
	case *ecdsa.PrivateKey:
		return k, nil
	case ed25519.PrivateKey:
		return k, nil
	default:
		return nil, ErrUnsupportedKey
	}
}
