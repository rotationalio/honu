package store

import (
	"fmt"
	"slices"

	"go.etcd.io/bbolt"
	berrors "go.etcd.io/bbolt/errors"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
)

//===========================================================================
// Index Management
//===========================================================================

// CreateIndex adds an index to an existing collection, identified by its ID or name,
// and fills it with the entries of every live object in the collection. The index is
// validated (see metadata.Index.Validate) and must not have the name of another index
// of the collection. Its ID is derived from the collection ID and its name (see
// IndexID), so replicas that create the same index agree on its ID; an ID set by the
// caller is replaced. The index is modified to hold its ID.
//
// The index is created in one write transaction that writes a new version of the
// collection metadata, creates the index bucket, and backfills it. If any object
// cannot be indexed, such as two objects with the same value of a unique index, the
// IndexError of the backfill is returned and the collection is unchanged. A backfill
// holds the database's single write transaction until it finishes, so writes to every
// collection wait for it.
func (s *Store) CreateIndex(collection any, idx *metadata.Index) (err error) {
	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	if idx == nil {
		return errors.ValidationError(nil, errors.MissingField("index"))
	}

	if err = idx.Validate(); err != nil {
		return err
	}

	var tx *bbolt.Tx
	if tx, err = s.db.Begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	collections := tx.Bucket(SystemCollections[:])

	var prev *metadata.Collection
	if prev, err = lookupCollection(collections, collection); err != nil {
		return err
	}

	if _, err = findIndex(prev.Indexes, idx.Name); err == nil {
		return errors.ValidationError(nil, errors.InvalidField("name", errors.ErrDuplicateIndex))
	}

	idx.ID = IndexID(prev.ID, idx.Name)

	var c *Collection
	if c, err = s.openBucket(tx, prev); err != nil {
		return err
	}

	// A bucket left by an index that was dropped without removing it is replaced, so
	// that the backfill starts from an empty bucket.
	if err = c.bkt.DeleteBucket(idx.ID[:]); err != nil && !errors.Is(err, berrors.ErrBucketNotFound) {
		return fmt.Errorf("could not delete stale bucket of index %s: %w", idx.Name, err)
	}

	if _, err = c.bkt.CreateBucket(idx.ID[:]); err != nil {
		return fmt.Errorf("could not create index %s in %s: %w", idx.Name, prev.Name, err)
	}

	if err = c.backfill(idx); err != nil {
		return err
	}

	next := *prev
	next.Indexes = append(slices.Clone(prev.Indexes), idx)
	if err = s.putCollection(collections, prev, &next); err != nil {
		return err
	}
	return tx.Commit()
}

// DropIndex removes an index, identified by its ID or name, from an existing
// collection, identified by its ID or name. It writes a new version of the collection
// metadata without the index and deletes the index bucket, so later writes no longer
// maintain it. ErrNoIndex is returned if the collection has no such index.
func (s *Store) DropIndex(collection, index any) (err error) {
	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	var tx *bbolt.Tx
	if tx, err = s.db.Begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	collections := tx.Bucket(SystemCollections[:])

	var prev *metadata.Collection
	if prev, err = lookupCollection(collections, collection); err != nil {
		return err
	}

	var idx *metadata.Index
	if idx, err = findIndex(prev.Indexes, index); err != nil {
		return err
	}

	var c *Collection
	if c, err = s.openBucket(tx, prev); err != nil {
		return err
	}

	// A missing bucket is not an error, so that an index whose bucket was lost can
	// still be dropped.
	if err = c.bkt.DeleteBucket(idx.ID[:]); err != nil && !errors.Is(err, berrors.ErrBucketNotFound) {
		return fmt.Errorf("could not delete bucket of index %s: %w", idx.Name, err)
	}

	next := *prev
	next.Indexes = slices.DeleteFunc(slices.Clone(prev.Indexes), func(other *metadata.Index) bool {
		return other.ID == idx.ID
	})
	if err = s.putCollection(collections, prev, &next); err != nil {
		return err
	}
	return tx.Commit()
}

// Opens the bucket of the collection in a write transaction of the store.
// ErrRepairCollection is returned if the bucket is missing.
func (s *Store) openBucket(tx *bbolt.Tx, info *metadata.Collection) (*Collection, error) {
	c := &Collection{Collection: *info, pid: s.pid, region: s.region}
	if c.bkt = tx.Bucket(info.ID[:]); c.bkt == nil {
		return nil, errors.Fmt("%w: missing bucket of collection %s", errors.ErrRepairCollection, info.Name)
	}
	return c, nil
}
