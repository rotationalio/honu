package store

import (
	"fmt"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/auth/users"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/ulid"
)

//===========================================================================
// System Records
//===========================================================================

// A system record is a versioned value of a system collection. It is stored as a
// system object, which has no metadata, so its ID and version come from the record
// itself, and it computes the index keys of its own fields.
type systemRecord interface {
	lani.Encodable
	lani.Decodable
	index.Document
	recordID() ulid.ULID
	recordVersion() *metadata.Version
}

// A database of the catalog as a system record.
type databaseRecord struct {
	*metadata.Database
}

func (r databaseRecord) recordID() ulid.ULID              { return r.ID }
func (r databaseRecord) recordVersion() *metadata.Version { return r.Version }

// A user as a system record.
type userRecord struct {
	*users.User
}

func (r userRecord) recordID() ulid.ULID              { return r.ID }
func (r userRecord) recordVersion() *metadata.Version { return r.Version }

// Returns the system collection with the ID, whose records are stored in the bucket, so
// that its indexes are maintained like the indexes of any collection. The indexes are
// those of the definition of the collection (see defaultCollections). Only the
// databases and users collections have records that can be indexed.
func (s *Store) recordCollection(bkt *bbolt.Bucket, id ulid.ULID) *Collection {
	c := &Collection{bkt: bkt, pid: s.pid, region: s.region}
	for _, info := range s.defaultCollections() {
		if info.ID == id {
			c.Collection = *info
		}
	}

	switch id {
	case SystemDatabases:
		c.newRecord = func() systemRecord { return databaseRecord{&metadata.Database{}} }
	case SystemUsers:
		c.newRecord = func() systemRecord { return userRecord{&users.User{}} }
	}
	return c
}

// Updates the indexes of a system collection and stores the record as a version of it,
// which must have a version. A tombstone removes the entries of the record. If the
// indexes reject the record (see writeIndexes), nothing is written; with replicated
// set, a UNIQUE conflict is resolved and returned instead.
func (c *Collection) putRecord(record systemRecord, replicated bool) (conflicts []Conflict, err error) {
	id, version := record.recordID(), record.recordVersion()

	if len(c.Indexes) > 0 {
		var prev, next index.Document
		if prev, err = c.latestDocument(id); err != nil {
			return nil, err
		}

		if !version.Tombstone {
			next = record
		}

		if conflicts, err = c.writeIndexes(id, &version.Scalar, prev, next, replicated); err != nil {
			return nil, err
		}
	}

	var data object.Object
	if data, err = object.MarshalSystem(record); err != nil {
		return nil, fmt.Errorf("could not marshal record %s of collection %s: %w", id, c.Name, err)
	}

	if err = c.bkt.Put(keys.New(id, &version.Scalar), data); err != nil {
		return nil, fmt.Errorf("could not store record %s of collection %s: %w", id, c.Name, err)
	}
	return conflicts, nil
}

// Like latestLive, for a collection of system records.
func (c *Collection) latestRecord(id ulid.ULID) (version *metadata.Version, document func() (index.Document, error), err error) {
	key, data := latestVersion(c.bkt, id)
	if key == nil {
		return nil, nil, nil
	}

	record := c.newRecord()
	if err = object.UnmarshalSystem(object.Object(data), record); err != nil {
		return nil, nil, errors.Fmt("%w: could not decode record %s: %w", errors.ErrRepairCollection, id, err)
	}

	if version = record.recordVersion(); version == nil || version.Tombstone {
		return nil, nil, nil
	}

	document = func() (index.Document, error) {
		return record, nil
	}
	return version, document, nil
}

// Calls fn with the ID and the value of the latest version of everything in a bucket of
// versions, in ID order. Versions of an ID are adjacent and ordered by version, so the
// last version seen for an ID is the latest. The latest version may be a tombstone,
// which fn must check for. Nested buckets, such as indexes, are skipped. If fn returns
// an error, the scan stops and returns it.
func eachLatest(bkt *bbolt.Bucket, fn func(id ulid.ULID, data []byte) error) error {
	var pending []byte
	var pendingID ulid.ULID

	err := bkt.ForEach(func(k, v []byte) error {
		if v == nil || keys.Key(k).Check() != nil {
			return nil
		}

		id := keys.Key(k).ObjectID()
		if pending != nil && id != pendingID {
			if err := fn(pendingID, pending); err != nil {
				return err
			}
		}

		pendingID, pending = id, v
		return nil
	})

	if err != nil || pending == nil {
		return err
	}
	return fn(pendingID, pending)
}
