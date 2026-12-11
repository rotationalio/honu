package store

import (
	"log/slog"

	"go.etcd.io/bbolt"
	berrors "go.etcd.io/bbolt/errors"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/region"
)

type Tx struct {
	tx          *bbolt.Tx
	opts        *TxOptions
	closed      bool
	rollbackErr error
	commitErr   error

	// The replica identity of the store, which collections opened by the transaction
	// stamp on every version that they write.
	pid    lamport.PID
	region region.Region

	// Collections metadata bucket.
	// cSpell: ignore cmbkt
	cmbkt *bbolt.Bucket

	// Cache of opened buckets for collections.
	collections map[ulid.ULID]*Collection
}

type TxOptions struct {
	ReadOnly    bool
	ClosedError bool
}

// Commits the transaction if it is writeable. If the transaction is read-only, then
// this is a no-op and returns nil (unlike bolt which will return an error). Commit
// can also be called multiple times safely without an error being returned.
func (t *Tx) Commit() error {
	if t.writeable() {
		t.commitErr = t.tx.Commit()
		t.closed = true

		if !t.opts.ClosedError && errors.Is(t.commitErr, berrors.ErrTxClosed) {
			t.commitErr = nil
		}

		// Clear the cached collections after a commit.
		t.collections = nil
		t.opts = nil
	}
	return t.commitErr
}

// Rollback the transaction if it is still open. If the transaction has already been
// committed or rolled back, then this is a no-op and returns nil (unlike bolt which
// will return an error). Rollback can also be called multiple times safely without
// an error being returned.
func (t *Tx) Rollback() error {
	if !t.closed {
		t.rollbackErr = t.tx.Rollback()
		t.closed = true

		if !t.opts.ClosedError && errors.Is(t.rollbackErr, berrors.ErrTxClosed) {
			t.rollbackErr = nil
		}

		// Clear the cached collections after a rollback.
		t.collections = nil
		t.opts = nil
	}
	return t.rollbackErr
}

// Collection opens the latest version of a collection by name if a string is supplied
// or by ID if a ulid.ULID. If the collection does not exist or has been dropped, an
// ErrNoCollection error is returned.
func (t *Tx) Collection(identifier any) (c *Collection, err error) {
	if t.closed {
		return nil, errors.ErrTxClosed
	}

	// Initialize the collections management system if it hasn't already been.
	if err = t.initialize(); err != nil {
		return nil, err
	}

	// Resolve the ID first so that a collection already opened in this transaction
	// is returned from the cache without decoding its metadata again.
	var (
		collectionID ulid.ULID
		name         string
	)

	if collectionID, name, err = resolveCollectionID(identifier); err != nil {
		return nil, err
	}

	if c, ok := t.collections[collectionID]; ok {
		if !matchesName(&c.Collection, name) {
			return nil, errors.ErrNoCollection
		}
		return c, nil
	}

	var meta *metadata.Collection
	if meta, err = latestCollection(t.cmbkt, collectionID); err != nil {
		return nil, err
	}

	if !matchesName(meta, name) {
		return nil, errors.ErrNoCollection
	}

	c = &Collection{
		Collection: *meta,
		pid:        t.pid,
		region:     t.region,
		readOnly:   t.opts.ReadOnly,
	}
	if c.bkt = t.tx.Bucket(collectionID[:]); c.bkt == nil {
		logger.Error("collection bucket does not exist", slog.String("collectionID", collectionID.String()))
		return nil, errors.ErrRepairCollection
	}

	t.collections[collectionID] = c
	return c, nil
}

// Has returns true if the object with the specified ID has any version (including
// tombstones) stored in the specified collection. See Exists() for checking if the
// latest version of the object is not a tombstone. The errors of Collection are
// returned if the collection cannot be opened, such as ErrNoCollection if it does not
// exist or has been dropped and ErrTxClosed if the transaction has ended.
func (t *Tx) Has(collection ulid.ULID, id ulid.ULID) (has bool, err error) {
	var c *Collection
	if c, err = t.Collection(collection); err != nil {
		return false, err
	}
	return c.Has(id), nil
}

// Exists returns true if the object with the specified ID exists in the specified
// collection and the latest version is not a tombstone (including a destroy marker).
// The same errors as Has are returned if the collection cannot be opened.
func (t *Tx) Exists(collection ulid.ULID, id ulid.ULID) (exists bool, err error) {
	var c *Collection
	if c, err = t.Collection(collection); err != nil {
		return false, err
	}
	return c.Exists(id), nil
}

// writeable returns true if the transaction is not read-only and has not been closed.
func (t *Tx) writeable() bool {
	return !t.opts.ReadOnly && !t.closed
}

// initialize the collection management system on the transaction if it hasn't already
// been initialized (including the collections bucket and cache)
func (t *Tx) initialize() error {
	if t.collections == nil {
		t.collections = make(map[ulid.ULID]*Collection)
	}

	if t.cmbkt == nil {
		t.cmbkt = t.tx.Bucket(SystemCollections[:])
		if t.cmbkt == nil {
			logger.Error("system collections bucket does not exist")
			return errors.ErrNotInitialized
		}
	}

	return nil
}
