package store

import (
	"bytes"
	"fmt"
	"log/slog"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

// Outcome reports what Apply did with a version received from a peer.
type Outcome uint8

const (
	// Applied means the version is later than the latest stored version of its object,
	// so it was stored and is now the latest version.
	Applied Outcome = iota + 1

	// Stomped means the version was applied and replaced a version with the same version
	// ID but a lower process ID, which lamport.Compare orders before it.
	Stomped

	// Skipped means the version is not later than the latest stored version of its
	// object, so nothing was written.
	Skipped
)

// Conflict records a value of a UNIQUE index that two objects both have after a
// replicated version is applied. The object with the later version keeps the index
// entry (Winner). The other object (Loser) stays stored, but it has no entry for the
// value until it is next written, and it is not indexed again if the winner is deleted
// before then.
type Conflict struct {
	Index  string
	Winner ulid.ULID
	Loser  ulid.ULID

	// Replicated reports whether the winner is the replicated version, so that it replaces
	// the local object's entry for the value. If false, the local object keeps the entry
	// and the replicated version is the loser.
	Replicated bool
}

// Apply stores a version of an object that a peer created, exactly as sent: its
// scalar, region, parent, and timestamps are kept. The version is stored only if it is
// later than the latest stored version of the object under lamport.Compare, so a
// version that is equal to or older than the latest is skipped and nothing is written.
// If the version is stored, the indexes of the collection are updated in the same
// transaction, as for Create and Update.
//
// A destroy marker that is later than the latest stored version removes the object's
// stored history, as Destroy does, and is stored in its place.
//
// A UNIQUE value that another object already holds does not reject the version. The
// later of the two objects keeps the value, and each such conflict is returned in
// conflicts and logged. Only the outcome Applied can come with conflicts.
//
// The metadata must belong to this collection (meta.CollectionID), and its version must
// be set. ErrWrongCollection and ErrNoVersion are returned otherwise. Unlike Create and
// Update, Apply does not assign the version, creation time, or collection ID.
func (c *Collection) Apply(meta *metadata.Metadata, data []byte) (outcome Outcome, conflicts []Conflict, err error) {
	if err = c.checkWritable(); err != nil {
		return 0, nil, err
	}

	if meta.Version == nil {
		return 0, nil, ErrNoVersion
	}

	if meta.CollectionID != c.ID {
		return 0, nil, ErrWrongCollection
	}

	var prev *metadata.Metadata
	if prev, err = c.latestStored(meta.ObjectID); err != nil {
		return 0, nil, err
	}

	outcome = Applied
	if prev != nil {
		if lamport.Compare(&meta.Version.Scalar, &prev.Version.Scalar) <= 0 {
			return Skipped, nil, nil
		}

		if meta.Version.Scalar.VID == prev.Version.Scalar.VID {
			outcome = Stomped
		}
	}

	// A destroy marker removes the object's history from this replica, as Destroy does,
	// so that only the marker is stored. It is stored even if this replica never had the
	// object, so that an older live version from a lagging replica cannot recreate it.
	if meta.IsDestroyed() {
		if err = c.removeVersions(meta); err != nil {
			return 0, nil, err
		}
	}

	if conflicts, err = c.putVersion(meta, data, true); err != nil {
		return 0, nil, err
	}

	for _, conflict := range conflicts {
		logger.Warn("replicated objects share a unique index value",
			slog.String("collection", c.Name),
			slog.String("index", conflict.Index),
			slog.String("winner", conflict.Winner.String()),
			slog.String("loser", conflict.Loser.String()),
		)
	}
	return outcome, conflicts, nil
}

// ApplyCollection stores a version of a collection that a peer changed, exactly as sent,
// and makes this store's copy of the collection match it. The version is stored only if
// it is later than the latest stored version of the collection under lamport.Compare;
// otherwise nothing changes and Skipped is returned.
//
// A live version creates the collection's bucket if this store does not have it. An
// index that the version adds, or changes, is created and filled from the objects that
// the collection already holds, so a UNIQUE index that those objects violate fails the
// apply. An index that the version removes, or changes, is deleted with its entries.
//
// A tombstone drops the collection: every stored version of its metadata is deleted, the
// tombstone is stored in their place, and the collection's bucket is deleted with its
// objects and indexes. A tombstone is stored even if this store never had the collection,
// so that an older live version from a lagging peer cannot recreate it.
//
// The ID must be derived from the name (ErrCollectionMismatch), and the version must be
// set (ErrNoVersion). A live version must also pass metadata.Collection.Validate.
func (s *Store) ApplyCollection(info *metadata.Collection) (outcome Outcome, err error) {
	if s.conf.ReadOnly {
		return 0, errors.ErrReadOnlyDB
	}

	if info.Version == nil {
		return 0, ErrNoVersion
	}

	if info.ID != CollectionID(info.Name) {
		return 0, ErrCollectionMismatch
	}

	if !info.IsTombstone() {
		if err = info.Validate(); err != nil {
			return 0, err
		}
	}

	var tx *bbolt.Tx
	if tx, err = s.begin(true); err != nil {
		return 0, fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	collections := tx.Bucket(SystemCollections[:])

	var prev *metadata.Collection
	if prev, err = latestCollectionVersion(collections, info.ID); err != nil {
		return 0, err
	}

	outcome = Applied
	var prevIndexes []*metadata.Index
	if prev != nil {
		if lamport.Compare(&info.Version.Scalar, &prev.Version.Scalar) <= 0 {
			return Skipped, nil
		}

		if info.Version.Scalar.VID == prev.Version.Scalar.VID {
			outcome = Stomped
		}

		if !prev.IsTombstone() {
			prevIndexes = prev.Indexes
		}
	}

	if info.IsTombstone() {
		err = s.dropFromPeer(tx, collections, info)
	} else {
		err = s.changeFromPeer(tx, collections, info, prevIndexes)
	}

	if err != nil {
		// The apply is rolled back and the caller receives the error. A UNIQUE index that
		// the local objects violate also needs an operator to act, so it is logged here
		// as well, since the replica cannot converge on this collection until it changes.
		if errors.Is(err, errors.ErrUniqueConflict) {
			logger.Error("could not apply the collection: a unique index cannot be built from its objects",
				slog.String("collection", info.Name), logger.Err(err))
		}
		return 0, err
	}

	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("could not commit the collection %s: %w", info.Name, err)
	}
	return outcome, nil
}

// Stores the tombstone of a collection that a peer dropped and deletes its bucket.
func (s *Store) dropFromPeer(tx *bbolt.Tx, collections *bbolt.Bucket, info *metadata.Collection) error {
	if err := deleteCollectionVersions(collections, info.ID); err != nil {
		return err
	}

	if err := putCollectionVersion(collections, info); err != nil {
		return err
	}

	// The bucket holds the objects and the index entries. It may not exist if this store
	// never had the collection.
	if tx.Bucket(info.ID[:]) == nil {
		return nil
	}

	if err := tx.DeleteBucket(info.ID[:]); err != nil {
		return fmt.Errorf("could not delete collection bucket %s: %w", info.Name, err)
	}
	return nil
}

// Stores a live version of a collection that a peer changed, and brings its indexes in
// line with the version. prevIndexes are the indexes of the stored version, or nil if
// the collection was dropped or never stored.
func (s *Store) changeFromPeer(tx *bbolt.Tx, collections *bbolt.Bucket, info *metadata.Collection, prevIndexes []*metadata.Index) (err error) {
	if err = putCollectionVersion(collections, info); err != nil {
		return err
	}

	var bucket *bbolt.Bucket
	if bucket, err = tx.CreateBucketIfNotExists(info.ID[:]); err != nil {
		return fmt.Errorf("could not create collection bucket %s: %w", info.Name, err)
	}

	// Delete the indexes that the version removes or changes before creating the ones
	// that it adds or changes, so that a changed index starts empty and is backfilled.
	deleted, created := diffIndexes(prevIndexes, info.Indexes)
	for _, idx := range deleted {
		if bucket.Bucket(idx.ID[:]) == nil {
			continue
		}

		if err = bucket.DeleteBucket(idx.ID[:]); err != nil {
			return fmt.Errorf("could not delete index %s of collection %s: %w", idx.Name, info.Name, err)
		}
	}

	if err = createIndexBuckets(bucket, info); err != nil {
		return err
	}

	c := &Collection{Collection: *info, bkt: bucket, pid: s.pid, region: s.region}
	for _, idx := range created {
		if err = c.backfill(idx); err != nil {
			return err
		}
	}
	return nil
}

// Returns the indexes to delete and the indexes to create to change the indexes of a
// collection from prev to next. Indexes are matched by name. An index whose type or field
// differs is both deleted and created, because its entries were computed differently.
func diffIndexes(prev, next []*metadata.Index) (deleted, created []*metadata.Index) {
	for _, p := range prev {
		if n := indexNamed(next, p.Name); n == nil || !sameIndex(p, n) {
			deleted = append(deleted, p)
		}
	}

	for _, n := range next {
		if p := indexNamed(prev, n.Name); p == nil || !sameIndex(p, n) {
			created = append(created, n)
		}
	}
	return deleted, created
}

// Returns the index with the name, or nil if there is none.
func indexNamed(indexes []*metadata.Index, name string) *metadata.Index {
	for _, idx := range indexes {
		if idx.Name == name {
			return idx
		}
	}
	return nil
}

// Reports whether two indexes with the same name have the same type and field, so that
// their entries are computed the same way.
func sameIndex(a, b *metadata.Index) bool {
	return a.Type == b.Type && a.Field != nil && b.Field != nil && *a.Field == *b.Field
}

// Stores the metadata of a collection version exactly as given, under its version key.
func putCollectionVersion(collections *bbolt.Bucket, info *metadata.Collection) error {
	data, err := object.MarshalSystem(info)
	if err != nil {
		return fmt.Errorf("could not marshal collection metadata %s: %w", info.Name, err)
	}

	if err = collections.Put(keys.New(info.ID, &info.Version.Scalar), data); err != nil {
		return fmt.Errorf("could not store collection metadata %s: %w", info.Name, err)
	}
	return nil
}

// Deletes every stored version of the collection's metadata. The keys are collected first
// because deleting from a bucket while iterating over it with a cursor can skip keys.
func deleteCollectionVersions(collections *bbolt.Bucket, collectionID ulid.ULID) error {
	var versions [][]byte
	prefix := keys.New(collectionID, nil).ObjectPrefix()
	cursor := collections.Cursor()
	for key, _ := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, _ = cursor.Next() {
		versions = append(versions, bytes.Clone(key))
	}

	for _, key := range versions {
		if err := collections.Delete(key); err != nil {
			return fmt.Errorf("could not delete collection version: %w", err)
		}
	}
	return nil
}
