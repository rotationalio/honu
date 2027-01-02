package store

import "go.rtnl.ai/honu/pkg/errors"

var (
	// ErrNameCollision is returned when a name derives the same ID as a different name
	// that is already stored.
	ErrNameCollision = errors.New("name has the same ID as a different stored name")

	// ErrWrongCollection is returned when a version is applied to a collection other than
	// the one the version belongs to.
	ErrWrongCollection = errors.New("the version belongs to a different collection")

	// ErrCollectionMismatch is returned when a collection version's ID is not derived from its name.
	ErrCollectionMismatch = errors.New("the collection ID does not match its name")

	// ErrNoVersion is returned when the metadata applied to an object has no version.
	ErrNoVersion = errors.New("the object metadata has no version")

	// ErrInvalidBackup is returned when an archive cannot be restored.
	ErrInvalidBackup = errors.New("the backup is not valid")

	// ErrDataNotEmpty is returned when a backup of a whole replica is restored into a
	// data directory that has databases.
	ErrDataNotEmpty = errors.New("the data directory is not empty")

	// ErrDataInUse is returned when a database is restored into a data directory whose
	// databases another process has open.
	ErrDataInUse = errors.New("the databases are in use")

	// ErrUnfinishedRestore is returned when a data directory is opened after a restore
	// into it did not finish.
	ErrUnfinishedRestore = errors.New("a restore did not finish: run it again")

	// ErrNotInCatalog is returned when a database has an open store but no live record
	// in the catalog of the system database.
	ErrNotInCatalog = errors.New("open database is not in the catalog")
)

var (
	// ErrNotSystem is returned when a system-only operation, such as managing users, is
	// called on the store of a database rather than the system store.
	ErrNotSystem = errors.New("the operation is only valid on the system store")

	// ErrNoUsers is returned when the users collection is missing from the system store.
	ErrNoUsers = errors.New("the users collection does not exist in the system database")

	// ErrNoPeers is returned when the replicas collection is missing from the system
	// store.
	ErrNoPeers = errors.New("the replicas collection does not exist in the system database")

	// ErrNotLocal is returned when the peer to register does not have the PID of the
	// local replica.
	ErrNotLocal = errors.New("only the local replica can be registered")

	// ErrSigningKeyNotFound is returned when no signing key has the ID.
	ErrSigningKeyNotFound = errors.New("no signing key has the ID")

	// ErrNoSigningKeys is returned when the signing keys collection is missing from the
	// system store.
	ErrNoSigningKeys = errors.New("the signing keys collection does not exist in the system database")

	// ErrUserNotFound is returned when no user has the ID or username.
	ErrUserNotFound = errors.New("user does not exist")
)

// errPeerUnchanged stops the registration of a peer whose stored record is current.
var errPeerUnchanged = errors.New("the peer is unchanged")

// errStopScan stops a scan of the users early, without reporting an error to the caller.
var errStopScan = errors.New("stop scanning users")
