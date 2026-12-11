package certs_test

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/certs"
	"go.rtnl.ai/honu/pkg/certs/certstest"
)

func TestParse(t *testing.T) {
	// One authority with two intermediates covers every ordering case; the chain's
	// blocks are leaf, intermediate B, intermediate A, root, key.
	ca := certstest.NewCA(t, 2)
	chain := ca.Issue(t)
	blocks := chain.Blocks(t)
	leaf, interB, interA, root, key := blocks[0], blocks[1], blocks[2], blocks[3], blocks[4]

	ecKey := chain.Key.(*ecdsa.PrivateKey)
	ecDER, err := x509.MarshalECPrivateKey(ecKey)
	require.NoError(t, err, "could not marshal the EC private key")

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err, "could not generate an RSA key")
	rsaBlocks := ca.IssueKey(t, rsaKey).Blocks(t)

	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err, "could not generate an Ed25519 key")
	edBlocks := ca.IssueKey(t, edKey).Blocks(t)

	x25519, err := ecdh.X25519().GenerateKey(rand.Reader)
	require.NoError(t, err, "could not generate an X25519 key")
	x25519DER, err := x509.MarshalPKCS8PrivateKey(x25519)
	require.NoError(t, err, "could not marshal the X25519 key")

	other := certstest.NewCA(t, 0)
	otherLeaf := other.Issue(t)

	text := func(s string) []byte { return []byte(s) }
	join := func(parts ...[]byte) (data []byte) {
		for _, part := range parts {
			data = append(data, part...)
		}
		return data
	}

	tests := []struct {
		name          string
		data          []byte
		err           error
		intermediates int
	}{
		{
			name:          "full chain",
			data:          certstest.Encode(leaf, interB, interA, root, key),
			intermediates: 2,
		},
		{
			name:          "one intermediate",
			data:          certstest.NewCA(t, 1).Issue(t).PEM(t),
			intermediates: 1,
		},
		{
			name: "no intermediates",
			data: certstest.NewCA(t, 0).Issue(t).PEM(t),
		},
		{
			name:          "text around blocks",
			data:          join(text("subject=CN=localhost\n"), certstest.Encode(leaf, interB, interA), text("# root\n"), certstest.Encode(root, key), text("\n")),
			intermediates: 2,
		},
		{
			name:          "EC private key",
			data:          certstest.Encode(leaf, interB, interA, root, &pem.Block{Type: certs.BlockECPrivateKey, Bytes: ecDER}),
			intermediates: 2,
		},
		{
			name:          "RSA private key",
			data:          certstest.Encode(rsaBlocks[0], interB, interA, root, &pem.Block{Type: certs.BlockRSAPrivateKey, Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}),
			intermediates: 2,
		},
		{
			name:          "RSA PKCS8 private key",
			data:          certstest.Encode(rsaBlocks...),
			intermediates: 2,
		},
		{
			name:          "Ed25519 private key",
			data:          certstest.Encode(edBlocks...),
			intermediates: 2,
		},
		{
			name: "empty",
			data: nil,
			err:  certs.ErrNoCertificates,
		},
		{
			name: "no PEM blocks",
			data: text("not a certificate chain\n"),
			err:  certs.ErrNoCertificates,
		},
		{
			name: "key first",
			data: certstest.Encode(key, leaf, interB, interA, root),
			err:  certs.ErrNoCertificates,
		},
		{
			name: "missing key",
			data: certstest.Encode(leaf, interB, interA, root),
			err:  certs.ErrMissingKey,
		},
		{
			name: "leaf only",
			data: certstest.Encode(leaf, key),
			err:  certs.ErrIncompleteChain,
		},
		{
			name: "certificate after key",
			data: certstest.Encode(leaf, interB, interA, key, root),
			err:  certs.ErrBlockAfterKey,
		},
		{
			name: "second key",
			data: certstest.Encode(leaf, interB, interA, root, key, key),
			err:  certs.ErrBlockAfterKey,
		},
		{
			name: "unexpected block",
			data: certstest.Encode(leaf, interB, interA, root, &pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: key.Bytes}),
			err:  certs.ErrUnexpectedBlock,
		},
		{
			name: "intermediates out of order",
			data: certstest.Encode(leaf, interA, interB, root, key),
			err:  certs.ErrChainOrder,
		},
		{
			name: "missing intermediate",
			data: certstest.Encode(leaf, interA, root, key),
			err:  certs.ErrChainOrder,
		},
		{
			name: "leaf from another authority",
			data: certstest.Encode(certstest.CertBlock(otherLeaf.Leaf), interB, interA, root, key),
			err:  certs.ErrChainOrder,
		},
		{
			name: "missing root",
			data: certstest.Encode(leaf, interB, interA, key),
			err:  certs.ErrRootNotSelfSigned,
		},
		{
			name: "root first",
			data: certstest.Encode(root, leaf, interB, interA, key),
			err:  certs.ErrLeafIsCA,
		},
		{
			name: "key of another certificate",
			data: certstest.Encode(leaf, interB, interA, root, otherLeaf.Blocks(t)[2]),
			err:  certs.ErrKeyMismatch,
		},
		{
			name: "unparseable certificate",
			data: certstest.Encode(&pem.Block{Type: certs.BlockCertificate, Bytes: []byte("garbage")}, root, key),
			err:  certs.ErrUnparseableCert,
		},
		{
			name: "unparseable key",
			data: certstest.Encode(leaf, interB, interA, root, &pem.Block{Type: certs.BlockPrivateKey, Bytes: []byte("garbage")}),
			err:  certs.ErrUnparseableKey,
		},
		{
			name: "unsupported key",
			data: certstest.Encode(leaf, interB, interA, root, &pem.Block{Type: certs.BlockPrivateKey, Bytes: x25519DER}),
			err:  certs.ErrUnsupportedKey,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := certs.Parse(tc.data)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected the chain file to be rejected for this reason")
				require.Nil(t, parsed, "expected no chain when the file is rejected")
				return
			}

			require.NoError(t, err, "expected a valid chain file to be parsed")
			require.False(t, parsed.Leaf.IsCA, "expected the first certificate to be the leaf")
			require.Len(t, parsed.Intermediates, tc.intermediates, "expected every certificate between the leaf and root to be an intermediate")
			require.True(t, parsed.Root.IsCA, "expected the last certificate to be the root CA")
			require.Equal(t, parsed.Root.RawSubject, parsed.Root.RawIssuer, "expected the root to be self-signed")
			require.NotNil(t, parsed.Key, "expected the private key to be parsed")
		})
	}
}

// Every certificate must be valid now and the chain must allow the leaf to be used
// for both server and client authentication, so that a replica with a certificate
// that would fail handshakes with clients or peers refuses to start.
func TestParseValidityAndUsage(t *testing.T) {
	ca := certstest.NewCA(t, 1)
	serverAuth := x509.ExtKeyUsageServerAuth
	clientAuth := x509.ExtKeyUsageClientAuth

	tests := []struct {
		name     string
		data     []byte
		err      error
		contains string
	}{
		{
			name:     "expired leaf",
			data:     ca.Issue(t, certstest.Expired()).PEM(t),
			err:      certs.ErrExpired,
			contains: "certificate 1",
		},
		{
			name:     "leaf not yet valid",
			data:     ca.Issue(t, certstest.NotYetValid()).PEM(t),
			err:      certs.ErrNotYetValid,
			contains: "certificate 1",
		},
		{
			name:     "expired intermediate",
			data:     certstest.NewCA(t, 1, certstest.Expired()).Issue(t).PEM(t),
			err:      certs.ErrExpired,
			contains: "certificate 2",
		},
		{
			name:     "expired root",
			data:     certstest.NewCA(t, 0, certstest.Expired()).Issue(t).PEM(t),
			err:      certs.ErrExpired,
			contains: "certificate 2",
		},
		{
			name: "leaf for server authentication only",
			data: ca.Issue(t, certstest.ExtKeyUsage(serverAuth)).PEM(t),
			err:  certs.ErrLeafUsage,
		},
		{
			name: "leaf for client authentication only",
			data: ca.Issue(t, certstest.ExtKeyUsage(clientAuth)).PEM(t),
			err:  certs.ErrLeafUsage,
		},
		{
			name: "leaf without extended key usage",
			data: ca.Issue(t, certstest.ExtKeyUsage()).PEM(t),
			err:  certs.ErrLeafUsage,
		},
		{
			name: "authority restricted to server authentication",
			data: certstest.NewCA(t, 1, certstest.ExtKeyUsage(serverAuth)).Issue(t).PEM(t),
			err:  certs.ErrChainUsage,
		},
		{
			name: "authority allows both usages",
			data: certstest.NewCA(t, 1, certstest.ExtKeyUsage(serverAuth, clientAuth)).Issue(t).PEM(t),
		},
		{
			name: "leaf lists other usages too",
			data: ca.Issue(t, certstest.ExtKeyUsage(serverAuth, clientAuth, x509.ExtKeyUsageCodeSigning)).PEM(t),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := certs.Parse(tc.data)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected the chain file to be rejected for this reason")
				if tc.contains != "" {
					require.ErrorContains(t, err, tc.contains, "expected the error to say which certificate in the file is invalid")
				}
				require.Nil(t, parsed, "expected no chain when the file is rejected")
				return
			}
			require.NoError(t, err, "expected a chain that is valid now and allows both usages to be parsed")
		})
	}
}

func TestLoad(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		chain := certstest.NewCA(t, 1).Issue(t)
		loaded, err := certs.Load(chain.WriteFile(t))
		require.NoError(t, err, "expected a valid chain file to load")
		require.True(t, chain.Leaf.Equal(loaded.Leaf), "expected the loaded leaf to be the first certificate in the file")
	})

	t.Run("Missing", func(t *testing.T) {
		_, err := certs.Load(filepath.Join(t.TempDir(), "missing.pem"))
		require.ErrorIs(t, err, os.ErrNotExist, "expected the file error to be returned so the operator can see the path is wrong")
	})

	t.Run("Invalid", func(t *testing.T) {
		chain := certstest.NewCA(t, 0).Issue(t)
		blocks := chain.Blocks(t)
		_, err := certs.Load(certstest.WriteFile(t, certstest.Encode(blocks[0], blocks[1])))
		require.ErrorIs(t, err, certs.ErrMissingKey, "expected Load to check the file the same way as Parse")
	})
}

func TestTLSCertificate(t *testing.T) {
	ca := certstest.NewCA(t, 2)
	chain, err := certs.Parse(ca.Issue(t).PEM(t))
	require.NoError(t, err, "could not parse the chain")

	cert := chain.TLSCertificate()
	require.Len(t, cert.Certificate, 3, "expected the leaf and both intermediates, without the root")
	require.Equal(t, chain.Leaf.Raw, cert.Certificate[0], "expected the leaf to be sent first")
	require.Equal(t, chain.Intermediates[0].Raw, cert.Certificate[1], "expected the issuer of the leaf to follow it")
	require.Equal(t, chain.Intermediates[1].Raw, cert.Certificate[2], "expected the intermediates in chain order")
	require.Equal(t, chain.Leaf, cert.Leaf, "expected the parsed leaf so the TLS stack does not parse it again")
	require.Equal(t, chain.Key, cert.PrivateKey, "expected the key of the leaf")
}

func TestCAPool(t *testing.T) {
	ca := certstest.NewCA(t, 1)
	chain, err := certs.Parse(ca.Issue(t).PEM(t))
	require.NoError(t, err, "could not parse the chain")
	pool := chain.CAPool()

	verify := func(cert *x509.Certificate) error {
		_, err := cert.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
		return err
	}

	require.NoError(t, verify(ca.Issue(t).Leaf), "expected a peer leaf from the same authority to verify without sending its intermediates")
	require.Error(t, verify(certstest.NewCA(t, 1).Issue(t).Leaf), "expected a peer leaf from another authority to be rejected")
}
