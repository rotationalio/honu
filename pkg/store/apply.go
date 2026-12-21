package store

import (
	"log/slog"

	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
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
