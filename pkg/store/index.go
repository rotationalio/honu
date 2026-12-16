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
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	collections := tx.Bucket(SystemCollections[:])

	var prev *metadata.Collection
	if prev, err = lookupCollection(collections, collection); err != nil {
		return err
	}

	// Index names are stored in their canonical form.
	idx.Canonicalize()
	if _, err = findIndex(prev.Indexes, idx.Name); err == nil {
		return errors.ValidationError(nil, errors.InvalidField("name", errors.ErrDuplicateIndex))
	}

	idx.ID = IndexID(prev.ID, idx.Name)

	var c *Collection
	if c, err = s.openBucket(tx, prev); err != nil {
		return err
	}

	// A bucket left by an index that was dropped without removing it is replaced.
	if err = c.rebuild(idx); err != nil {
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
	if tx, err = s.begin(true); err != nil {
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

// UpdateIndex checks an update to an index, identified by its ID or name, of an
// existing collection, identified by its ID or name. The ID, name, type, field, and
// ref of an index cannot be changed, and an index has no other attributes, so nothing
// is written: idx is replaced by the stored index. Attributes left at their zero value
// in idx are not compared, and ValidationErrors wrapping ErrIndexImmutable list every
// attribute that differs from the stored index. ErrNoIndex is returned if the
// collection has no such index.
func (s *Store) UpdateIndex(collection, identifier any, index *metadata.Index) (err error) {
	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	if index == nil {
		return errors.ValidationError(nil, errors.MissingField("index"))
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	var info *metadata.Collection
	if info, err = lookupCollection(tx.Bucket(SystemCollections[:]), collection); err != nil {
		return err
	}

	var stored *metadata.Index
	if stored, err = findIndex(info.Indexes, identifier); err != nil {
		return err
	}

	var fields []*errors.FieldError
	if !index.ID.IsZero() && index.ID != stored.ID {
		fields = append(fields, errors.InvalidField("id", errors.ErrIndexImmutable))
	}
	if index.Name != "" && metadata.CanonicalName(index.Name) != stored.Name {
		fields = append(fields, errors.InvalidField("name", errors.ErrIndexImmutable))
	}
	if index.Type != metadata.IndexTypeUnknown && index.Type != stored.Type {
		fields = append(fields, errors.InvalidField("type", errors.ErrIndexImmutable))
	}
	if index.Field != nil && !sameField(index.Field, stored.Field) {
		fields = append(fields, errors.InvalidField("field", errors.ErrIndexImmutable))
	}
	if index.Ref != nil && !sameField(index.Ref, stored.Ref) {
		fields = append(fields, errors.InvalidField("ref", errors.ErrIndexImmutable))
	}

	if len(fields) > 0 {
		return errors.ValidationError(nil, fields...)
	}

	*index = *stored
	return nil
}

// Reindex rebuilds an index, identified by its ID or name, of an existing collection,
// identified by its ID or name, or every index of the collection if index is nil. Each
// index bucket is emptied and backfilled from the live objects of the collection, which
// repairs an index whose entries were lost or corrupted. The collection metadata is
// not changed. Like CreateIndex, the rebuild holds the database's single write
// transaction until it finishes, and if any object cannot be indexed its IndexError is
// returned and no index is changed.
func (s *Store) Reindex(collection, index any) (err error) {
	if s.conf.ReadOnly {
		return errors.ErrReadOnlyDB
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	var info *metadata.Collection
	if info, err = lookupCollection(tx.Bucket(SystemCollections[:]), collection); err != nil {
		return err
	}

	indexes := info.Indexes
	if index != nil {
		var idx *metadata.Index
		if idx, err = findIndex(info.Indexes, index); err != nil {
			return err
		}
		indexes = []*metadata.Index{idx}
	}

	var c *Collection
	if c, err = s.openBucket(tx, info); err != nil {
		return err
	}

	for _, idx := range indexes {
		if err = c.rebuild(idx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Replaces the bucket of the index, if there is one, with an empty bucket and backfills
// it from the live objects of the collection.
func (c *Collection) rebuild(idx *metadata.Index) (err error) {
	if err = c.bkt.DeleteBucket(idx.ID[:]); err != nil && !errors.Is(err, berrors.ErrBucketNotFound) {
		return fmt.Errorf("could not delete bucket of index %s: %w", idx.Name, err)
	}

	if _, err = c.bkt.CreateBucket(idx.ID[:]); err != nil {
		return fmt.Errorf("could not create index %s in %s: %w", idx.Name, c.Name, err)
	}
	return c.backfill(idx)
}

// Reports whether two fields are both nil or have the same name, type, and collection.
func sameField(a, b *metadata.Field) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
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
