// Package certstest creates certificate authorities and certificate chain PEM files
// for tests, so that no keys are checked into the repository.
package certstest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.rtnl.ai/honu/pkg/certs"
)

// CA is a certificate authority with a root certificate and zero or more intermediate
// certificates, the last of which issues leaf certificates.
type CA struct {
	Root          *x509.Certificate
	Intermediates []*x509.Certificate // ordered from the root to the issuer of leaves
	keys          []crypto.Signer     // the key of the root, then of each intermediate
}

// NewCA creates a certificate authority with a root and the given number of
// intermediate certificates, each issued by the one before it. The options apply to
// the root and to every intermediate.
func NewCA(t testing.TB, intermediates int, opts ...Option) *CA {
	t.Helper()
	ca := &CA{}

	key := NewKey(t)
	ca.Root = create(t, &x509.Certificate{
		Subject:               pkix.Name{CommonName: "Honu Test Root CA"},
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}, nil, key, key, opts)
	ca.keys = append(ca.keys, key)

	for i := range intermediates {
		key = NewKey(t)
		cert := create(t, &x509.Certificate{
			Subject:               pkix.Name{CommonName: "Honu Test Intermediate CA " + string(rune('A'+i))},
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		}, ca.issuer(), ca.keys[len(ca.keys)-1], key, opts)
		ca.Intermediates = append(ca.Intermediates, cert)
		ca.keys = append(ca.keys, key)
	}

	return ca
}

// Issue creates a leaf certificate for 127.0.0.1 and localhost, valid for both server
// and client authentication as a replica's certificate must be, and returns its chain.
func (ca *CA) Issue(t testing.TB, opts ...Option) *Chain {
	t.Helper()
	return ca.IssueKey(t, NewKey(t), opts...)
}

// IssueKey is like Issue but certifies the given key, such as an RSA key.
func (ca *CA) IssueKey(t testing.TB, key crypto.Signer, opts ...Option) *Chain {
	t.Helper()
	leaf := create(t, &x509.Certificate{
		Subject:               pkix.Name{CommonName: "localhost"},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}, ca.issuer(), ca.keys[len(ca.keys)-1], key, opts)

	chain := &Chain{Leaf: leaf, Root: ca.Root, Key: key}
	for _, cert := range slices.Backward(ca.Intermediates) {
		chain.Intermediates = append(chain.Intermediates, cert)
	}
	return chain
}

// Returns the certificate that issues the next certificate.
func (ca *CA) issuer() *x509.Certificate {
	if len(ca.Intermediates) > 0 {
		return ca.Intermediates[len(ca.Intermediates)-1]
	}
	return ca.Root
}

// Chain is a leaf certificate and its key with the certificates that issued it, in the
// order of a certificate chain file.
type Chain struct {
	Leaf          *x509.Certificate
	Intermediates []*x509.Certificate // ordered from the issuer of the leaf to the root
	Root          *x509.Certificate
	Key           crypto.Signer
}

// Blocks returns the PEM blocks of the chain in the order of a certificate chain file:
// the leaf, the intermediates, the root, and then the key in PKCS #8 encoding. Tests
// can reorder, drop, or replace blocks and Encode them to create invalid files.
func (c *Chain) Blocks(t testing.TB) []*pem.Block {
	t.Helper()
	blocks := []*pem.Block{CertBlock(c.Leaf)}
	for _, cert := range c.Intermediates {
		blocks = append(blocks, CertBlock(cert))
	}
	blocks = append(blocks, CertBlock(c.Root))

	der, err := x509.MarshalPKCS8PrivateKey(c.Key)
	if err != nil {
		t.Fatalf("could not marshal private key: %s", err)
	}
	return append(blocks, &pem.Block{Type: certs.BlockPrivateKey, Bytes: der})
}

// PEM returns the contents of a valid certificate chain file for the chain.
func (c *Chain) PEM(t testing.TB) []byte {
	t.Helper()
	return Encode(c.Blocks(t)...)
}

// WriteFile writes a valid certificate chain file for the chain to a temporary
// directory that is removed when the test ends, and returns its path.
func (c *Chain) WriteFile(t testing.TB) string {
	t.Helper()
	return WriteFile(t, c.PEM(t))
}

// TLSCertificate returns the leaf and intermediates with the key, to present in a TLS
// handshake. Unlike certs.Chain, it does not check the chain, so tests can present
// certificates that a replica would refuse to load.
func (c *Chain) TLSCertificate() tls.Certificate {
	cert := tls.Certificate{Certificate: [][]byte{c.Leaf.Raw}, PrivateKey: c.Key, Leaf: c.Leaf}
	for _, inter := range c.Intermediates {
		cert.Certificate = append(cert.Certificate, inter.Raw)
	}
	return cert
}

// RootPool returns a pool with the root certificate of the chain, to trust the CA
// that issued it.
func (c *Chain) RootPool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(c.Root)
	return pool
}

// CertBlock returns the PEM block of a certificate.
func CertBlock(cert *x509.Certificate) *pem.Block {
	return &pem.Block{Type: certs.BlockCertificate, Bytes: cert.Raw}
}

// Encode concatenates the PEM encoding of the blocks.
func Encode(blocks ...*pem.Block) []byte {
	var data []byte
	for _, block := range blocks {
		data = append(data, pem.EncodeToMemory(block)...)
	}
	return data
}

// WriteFile writes data to a file in a temporary directory that is removed when the
// test ends, and returns its path.
func WriteFile(t testing.TB, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chain.pem")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("could not write certificate chain file: %s", err)
	}
	return path
}

// NewKey generates an ECDSA P-256 key, which is fast enough to create in every test.
func NewKey(t testing.TB) crypto.Signer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("could not generate key: %s", err)
	}
	return key
}

// Option changes the template of a certificate before it is created, to create
// certificates that a valid chain file must not contain.
type Option func(*x509.Certificate)

// Expired creates a certificate that expired an hour ago.
func Expired() Option {
	return func(c *x509.Certificate) {
		c.NotBefore = time.Now().Add(-48 * time.Hour)
		c.NotAfter = time.Now().Add(-time.Hour)
	}
}

// NotYetValid creates a certificate that becomes valid in an hour.
func NotYetValid() Option {
	return func(c *x509.Certificate) {
		c.NotBefore = time.Now().Add(time.Hour)
		c.NotAfter = time.Now().Add(48 * time.Hour)
	}
}

// ExtKeyUsage replaces the extended key usages of a certificate. With no usages, the
// certificate has no extended key usage extension.
func ExtKeyUsage(usages ...x509.ExtKeyUsage) Option {
	return func(c *x509.Certificate) {
		c.ExtKeyUsage = usages
	}
}

// Creates a certificate from the template for the public key of subject, signed by
// the parent certificate with its key. A nil parent creates a self-signed certificate.
// The options are applied after the defaults, so they can replace them.
func create(t testing.TB, template, parent *x509.Certificate, parentKey, subject crypto.Signer, opts []Option) *x509.Certificate {
	t.Helper()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		t.Fatalf("could not generate serial number: %s", err)
	}

	template.SerialNumber = serial
	template.NotBefore = time.Now().Add(-time.Hour)
	template.NotAfter = time.Now().Add(24 * time.Hour)
	for _, opt := range opts {
		opt(template)
	}

	if parent == nil {
		parent = template
	}

	der, err := x509.CreateCertificate(rand.Reader, template, parent, subject.Public(), parentKey)
	if err != nil {
		t.Fatalf("could not create certificate: %s", err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("could not parse certificate: %s", err)
	}
	return cert
}
