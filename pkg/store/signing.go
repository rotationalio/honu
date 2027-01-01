package store

import (
	"bytes"
	"fmt"
	"os"
	"time"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// SigningKeys returns the public records of every signing key in the SystemSigning
// collection, including the keys of other replicas. The seeds are not stored here.
// ErrNotSystem is returned for any store but the system store.
func (s *Store) SigningKeys() (list []*sign.Key, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemSigning[:])
	if bkt == nil {
		return nil, ErrNoSigningKeys
	}

	// Keys are written once and never updated, so every stored version is a key.
	err = bkt.ForEach(func(k, v []byte) error {
		if v == nil || keys.Key(k).Check() != nil {
			return nil
		}

		key := &sign.Key{}
		if err := object.UnmarshalSystem(object.Object(v), key); err != nil {
			return fmt.Errorf("could not decode signing key at %x: %w", k, err)
		}

		list = append(list, key)
		return nil
	})
	return list, err
}

// RetrieveSigningKey returns the public record of the signing key with the ID, which
// may belong to any replica. The seed is not stored, so the key cannot sign. It returns
// ErrSigningKeyNotFound if no key has the ID, and ErrNotSystem for any store but the
// system store.
func (s *Store) RetrieveSigningKey(id ulid.ULID) (key *sign.Key, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemSigning[:])
	if bkt == nil {
		return nil, ErrNoSigningKeys
	}

	// Keys are written once, so the latest version is the record of the key.
	_, data := latestVersion(bkt, id)
	if data == nil {
		return nil, ErrSigningKeyNotFound
	}

	key = &sign.Key{}
	if err = object.UnmarshalSystem(object.Object(data), key); err != nil {
		return nil, fmt.Errorf("could not decode signing key %s: %w", id, err)
	}
	return key, nil
}

// EnsureSigningKey makes sure that this replica has a signing key that is valid at now.
// If it has no valid key, it creates one that is valid from now. If its current key is
// within the lead time of expiring, it creates the next key, valid from the expiry of the
// current key, so that the next key replicates before it is needed. A key is created
// only if its successor does not already exist, so calling it again does nothing.
//
// The seed of each new key is written to the secret directory before its record is
// stored, so that a record never exists without its seed. Read-only replicas do nothing.
// ErrNotSystem is returned for any store but the system store.
func (s *Store) EnsureSigningKey(secretDir string, now time.Time, lifetime, lead time.Duration) (err error) {
	if !s.system {
		return ErrNotSystem
	}

	if s.conf.ReadOnly {
		return nil
	}

	var all []*sign.Key
	if all, err = s.SigningKeys(); err != nil {
		return err
	}

	// The keys of this replica are the ones it can sign with.
	replica := uint32(s.pid)
	var current *sign.Key
	for _, key := range all {
		if key.Replica != replica || !key.Valid(now) {
			continue
		}

		var seeded bool
		if seeded, err = hasSeed(key, secretDir); err != nil {
			return err
		}

		if seeded && (current == nil || key.NotBefore.After(current.NotBefore)) {
			current = key
		}
	}

	if current == nil {
		return s.newSigningKey(secretDir, now, lifetime)
	}

	// The current key is not yet within the lead time of expiring.
	if now.Before(current.NotAfter.Add(-lead)) {
		return nil
	}

	// The successor is valid from the expiry of the current key, so it exists if a key of
	// this replica starts there.
	for _, key := range all {
		if key.Replica == replica && key.NotBefore.Equal(current.NotAfter) {
			if seeded, err := hasSeed(key, secretDir); err != nil || seeded {
				return err
			}
		}
	}

	return s.newSigningKey(secretDir, current.NotAfter, lifetime)
}

// Reports whether the secret directory has the seed of the key, which is needed to
// sign with it. A seed that exists but cannot be read is an error.
func hasSeed(key *sign.Key, secretDir string) (bool, error) {
	if err := key.ReadSeed(secretDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("could not read the seed of signing key %s: %w", key.ID, err)
	}
	return true, nil
}

// Creates a signing key for this replica that is valid from notBefore for the lifetime,
// writes its seed to the secret directory, and then stores its record.
//
// The key is valid from the start of the second that notBefore is in. Tokens carry their
// issue time in whole seconds, so a key that became valid partway through a second would
// reject the tokens that are issued in that second, and the lookup of the key for them
// would find no key either.
func (s *Store) newSigningKey(secretDir string, notBefore time.Time, lifetime time.Duration) (err error) {
	version := &metadata.Version{Scalar: s.pid.Next(nil), Region: s.region}
	notBefore = notBefore.Truncate(time.Second)

	var key *sign.Key
	if key, err = sign.Generate(uint32(s.pid), notBefore, lifetime, version); err != nil {
		return err
	}

	if err = key.WriteSeed(secretDir); err != nil {
		return fmt.Errorf("could not store the seed of signing key %s: %w", key.ID, err)
	}

	return s.createSigningKey(key)
}

// putSigningKey stores the record of the signing key in the SystemSigning collection and
// its entry in the index, in the transaction. Every write of a signing key goes through
// it, so the index holds an entry for every record.
func putSigningKey(tx *bbolt.Tx, key *sign.Key) (err error) {
	bkt := tx.Bucket(SystemSigning[:])
	if bkt == nil {
		return ErrNoSigningKeys
	}

	var data object.Object
	if data, err = object.MarshalSystem(key); err != nil {
		return fmt.Errorf("could not marshal signing key %s: %w", key.ID, err)
	}

	if err = bkt.Put(keys.New(key.ID, &key.Version.Scalar), data); err != nil {
		return fmt.Errorf("could not store signing key %s: %w", key.ID, err)
	}

	var index *bbolt.Bucket
	if index, err = bkt.CreateBucketIfNotExists(SystemSigningIndex[:]); err != nil {
		return fmt.Errorf("could not create the signing key index: %w", err)
	}

	signingIndexKey, _ := key.Keys(nil)
	if err = index.Put(signingIndexKey[0], key.ID[:]); err != nil {
		return fmt.Errorf("could not index signing key %s: %w", key.ID, err)
	}
	return nil
}

// Returns the key of the replica that is valid at now and has the latest not before time,
// breaking ties by the greater key ID. The index is sorted by replica, then expiry, so the
// lookup seeks to the first key of the replica that expires at or after now and reads the
// keys of the replica forward from there.
//
// If usable is not nil, it is called with each valid key, and the keys for which it
// returns false are skipped, such as a key that this replica has no seed to sign with. An
// error from usable stops the lookup and is returned. If usable is nil, every valid key is
// considered.
//
// ErrNoSigningKeys is returned if no key of the replica is both valid at now and usable,
// and ErrNotSystem for any store but the system store.
func (s *Store) signingKeyAt(replica uint32, now time.Time, usable func(*sign.Key) (bool, error)) (key *sign.Key, err error) {
	if !s.system {
		return nil, ErrNotSystem
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return nil, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	bkt := tx.Bucket(SystemSigning[:])
	if bkt == nil {
		return nil, ErrNoSigningKeys
	}

	index := bkt.Bucket(SystemSigningIndex[:])
	if index == nil {
		return nil, ErrNoSigningKeys
	}

	// A key with a zero ID sorts before every key that expires at now, so the seek starts
	// at the first key of the replica that has not expired by now.
	seeks, _ := (&sign.Key{Replica: replica, NotAfter: now}).Keys(nil)
	seek := seeks[0]
	prefix := seek[:4]

	cursor := index.Cursor()
	for k, v := cursor.Seek(seek); k != nil && bytes.HasPrefix(k, prefix); k, v = cursor.Next() {
		var id ulid.ULID
		copy(id[:], v)

		_, data := latestVersion(bkt, id)
		if data == nil {
			return nil, fmt.Errorf("signing key %s is indexed but has no record: %w", id, ErrSigningKeyNotFound)
		}

		candidate := &sign.Key{}
		if err = object.UnmarshalSystem(object.Object(data), candidate); err != nil {
			return nil, fmt.Errorf("could not decode signing key %s: %w", id, err)
		}

		if !candidate.Valid(now) {
			continue
		}

		if usable != nil {
			if ok, err := usable(candidate); err != nil {
				return nil, err
			} else if !ok {
				continue
			}
		}

		if key == nil || candidate.NotBefore.After(key.NotBefore) || (candidate.NotBefore.Equal(key.NotBefore) && bytes.Compare(candidate.ID[:], key.ID[:]) > 0) {
			key = candidate
		}
	}

	if key == nil {
		return nil, ErrNoSigningKeys
	}
	return key, nil
}

// Stores the record of the signing key and its index entry in the SystemSigning
// collection, in one transaction.
func (s *Store) createSigningKey(key *sign.Key) (err error) {
	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	if err = putSigningKey(tx, key); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("could not commit signing key %s: %w", key.ID, err)
	}
	return nil
}
