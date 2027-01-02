// Package sign holds the ML-DSA-44 signing keys that replicas use to sign and verify
// tokens. The public record of a key, with its validity window, is a system object that
// replicates. The private seed is written only to the replica that created the key, to a
// file in its secret directory, and is never replicated.
package sign

import (
	"bytes"
	"crypto/mldsa"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/ulid"
)

// Algorithm is the name of the signature algorithm of every key, as it appears in tokens.
const Algorithm = "ML-DSA-44"

// SeedSize is the length of an ML-DSA-44 seed, in bytes, as defined by FIPS 204.
const SeedSize = 32

// Key is the public record of a signing key. The ID is the key ID (kid) in the header of
// a token. The replica is the process ID of the replica that created the key, and the
// key is valid from NotBefore up to NotAfter.
type Key struct {
	ID        ulid.ULID
	Replica   uint32
	Algorithm string
	Public    []byte
	NotBefore time.Time
	NotAfter  time.Time
	Version   *metadata.Version
	Created   time.Time
	seed      []byte
}

// Generate creates a signing key for the replica that is valid from notBefore for the
// lifetime. It returns the record and the seed. The caller must store the seed only on
// this replica, and must store the record only after the seed is stored. The version is
// set on the key, not copied, and its Created time is set to the key's creation time.
func Generate(replica uint32, notBefore time.Time, lifetime time.Duration, version *metadata.Version) (key *Key, err error) {
	seed := make([]byte, SeedSize)
	if _, err = rand.Read(seed); err != nil {
		return nil, fmt.Errorf("could not generate a signing key seed: %w", err)
	}

	var sk *mldsa.PrivateKey
	if sk, err = mldsa.NewPrivateKey(mldsa.MLDSA44(), seed); err != nil {
		return nil, fmt.Errorf("could not derive the signing key from its seed: %w", err)
	}

	now := time.Now()
	key = &Key{
		ID:        ulid.Make(),
		Replica:   replica,
		Algorithm: Algorithm,
		Public:    sk.PublicKey().Bytes(),
		NotBefore: notBefore,
		NotAfter:  notBefore.Add(lifetime),
		Version:   version,
		Created:   now,
		seed:      seed,
	}

	if key.Version != nil {
		key.Version.Created = now
	} else {
		key.Version = &metadata.Version{Created: now}
	}
	return key, nil
}

// Valid reports whether the key is valid at or after NotBefore, and before NotAfter.
func (k *Key) Valid(at time.Time) bool {
	return !at.Before(k.NotBefore) && at.Before(k.NotAfter)
}

// Signer returns the private key for the record, derived from its seed. ErrSeedMismatch
// is returned if the seed does not produce the record's public key, so that the seed of
// another key is not used.
func (k *Key) Signer() (*mldsa.PrivateKey, error) {
	if len(k.seed) == 0 {
		return nil, ErrMissingSeed
	}

	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA44(), k.seed)
	if err != nil {
		return nil, fmt.Errorf("could not derive the signing key from its seed: %w", err)
	}

	if !bytes.Equal(sk.PublicKey().Bytes(), k.Public) {
		return nil, ErrSeedMismatch
	}
	return sk, nil
}

// SeedPath returns the path of the seed file of the key with the ID in the directory.
func (k *Key) SeedPath(dir string) string {
	return filepath.Join(dir, k.ID.String()+".seed")
}

// WriteSeed stores the seed of the key with the ID in the directory. The directory is
// created with mode 0700 if it does not exist. The seed is written to a temporary file
// with mode 0600 and then renamed into place, so that a crash never leaves a partial seed.
func (k *Key) WriteSeed(dir string) (err error) {
	if len(k.seed) != SeedSize {
		return ErrSeedSize
	}

	if err = os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("could not create the seed directory: %w", err)
	}

	var tmp *os.File
	if tmp, err = os.CreateTemp(dir, k.ID.String()+".*.tmp"); err != nil {
		return fmt.Errorf("could not create the seed file: %w", err)
	}

	// The temporary file is removed unless it is renamed into place.
	defer os.Remove(tmp.Name())

	if _, err = tmp.Write(k.seed); err != nil {
		tmp.Close()
		return fmt.Errorf("could not write the seed file: %w", err)
	}

	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("could not sync the seed file: %w", err)
	}

	if err = tmp.Close(); err != nil {
		return fmt.Errorf("could not close the seed file: %w", err)
	}

	if err = os.Rename(tmp.Name(), k.SeedPath(dir)); err != nil {
		return fmt.Errorf("could not move the seed file into place: %w", err)
	}
	return nil
}

// ReadSeed returns the seed of the key with the ID from the directory. ErrSeedPermissions
// is returned if the file is readable by group or others, and ErrSeedSize if it is not
// exactly SeedSize bytes. A missing file is reported as os.ErrNotExist.
func (k *Key) ReadSeed(dir string) (err error) {
	path := k.SeedPath(dir)

	var info os.FileInfo
	if info, err = os.Stat(path); err != nil {
		return fmt.Errorf("could not read the seed file: %w", err)
	}

	if info.Mode().Perm()&0o077 != 0 {
		return ErrSeedPermissions
	}

	if k.seed, err = os.ReadFile(path); err != nil {
		return fmt.Errorf("could not read the seed file: %w", err)
	}

	if len(k.seed) != SeedSize {
		return ErrSeedSize
	}
	return nil
}

// IndexKey returns the key of the signing key in the signing key index: the replica,
// then the expiry of the key in Unix nanoseconds, then the key ID, all big-endian so
// that the keys of a replica sort by expiry. A key of a replica is therefore found by
// seeking to its prefix. The index is maintained by the store apart from the indexes of
// collections, so the signing key is not an index.Document.
//
// NOTE: have Key implement [index.Document] if other index operations are required.
func (k *Key) IndexKey() keys.Index {
	key := make(keys.Index, 4+8+16)
	binary.BigEndian.PutUint32(key[0:4], k.Replica)
	binary.BigEndian.PutUint64(key[4:12], uint64(k.NotAfter.UnixNano()))
	copy(key[12:], k.ID[:])
	return key
}

//===========================================================================
// Lani Encoding
//===========================================================================

var (
	_ lani.Encodable = (*Key)(nil)
	_ lani.Decodable = (*Key)(nil)
)

func (k *Key) Size() (s int) {
	// ID (ULID), Replica (uvarint), Algorithm and Public (length-prefixed)
	s = 16 + lani.SizeUvarint(uint64(k.Replica))
	s += lani.SizeUvarint(uint64(len(k.Algorithm))) + len(k.Algorithm)
	s += lani.SizeUvarint(uint64(len(k.Public))) + len(k.Public)

	// The version is nil-able and is encoded with a not nil bool followed by the struct.
	s += 1
	if k.Version != nil {
		s += k.Version.Size()
	}

	s += lani.SizeTime(k.NotBefore)
	s += lani.SizeTime(k.NotAfter)
	s += lani.SizeTime(k.Created)
	return s
}

func (k *Key) Encode(e *lani.Encoder) (n int, err error) {
	var m int
	if m, err = e.EncodeULID(k.ID); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeUint32(k.Replica); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeString(k.Algorithm); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.Encode(k.Public); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeStruct(k.Version); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(k.NotBefore); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(k.NotAfter); err != nil {
		return n + m, err
	}
	n += m

	if m, err = e.EncodeTime(k.Created); err != nil {
		return n + m, err
	}
	n += m
	return n, nil
}

func (k *Key) Decode(d *lani.Decoder) (err error) {
	k.Version = &metadata.Version{}

	if k.ID, err = d.DecodeULID(); err != nil {
		return err
	}

	if k.Replica, err = d.DecodeUint32(); err != nil {
		return err
	}

	if k.Algorithm, err = d.DecodeString(); err != nil {
		return err
	}

	if k.Public, err = d.Decode(); err != nil {
		return err
	}

	var isNil bool
	if isNil, err = d.DecodeStruct(k.Version); err != nil {
		return err
	} else if isNil {
		k.Version = nil
	}

	if k.NotBefore, err = d.DecodeTime(); err != nil {
		return err
	}

	if k.NotAfter, err = d.DecodeTime(); err != nil {
		return err
	}

	if k.Created, err = d.DecodeTime(); err != nil {
		return err
	}
	return nil
}
