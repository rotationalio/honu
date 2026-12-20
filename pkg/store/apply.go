package store

import (
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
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

// Apply stores a version of an object that a peer created, exactly as sent: its
// scalar, region, parent, and timestamps are kept. The version is stored only if it is
// later than the latest stored version of the object under lamport.Compare, so a
// version that is equal to or older than the latest is skipped and nothing is written.
// If the version is stored, the indexes of the collection are updated in the same
// transaction, as for Create and Update.
//
// The metadata must belong to this collection (meta.CollectionID), and its version must
// be set. ErrWrongCollection and ErrNoVersion are returned otherwise. Unlike Create and
// Update, Apply does not assign the version, creation time, or collection ID.
func (c *Collection) Apply(meta *metadata.Metadata, data []byte) (outcome Outcome, err error) {
	if err = c.checkWritable(); err != nil {
		return 0, err
	}

	if meta.Version == nil {
		return 0, ErrNoVersion
	}

	if meta.CollectionID != c.ID {
		return 0, ErrWrongCollection
	}

	var prev *metadata.Metadata
	if prev, err = c.latestStored(meta.ObjectID); err != nil {
		return 0, err
	}

	outcome = Applied
	if prev != nil {
		if lamport.Compare(&meta.Version.Scalar, &prev.Version.Scalar) <= 0 {
			return Skipped, nil
		}

		if meta.Version.Scalar.VID == prev.Version.Scalar.VID {
			outcome = Stomped
		}
	}

	if err = c.put(meta, data); err != nil {
		return 0, err
	}
	return outcome, nil
}
