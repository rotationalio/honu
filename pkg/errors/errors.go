package errors

import (
	"errors"
	"fmt"
	"net/http"
)

// TODO: remove this error when we release Honu v1.0.0!
var ErrNotImplemented = Status(http.StatusNotImplemented, "not feature has not been implemented yet")

// ErrInternal is the reply sent to clients for any error that is not a status error, so
// that internal details such as storage or file errors are logged but never sent.
var ErrInternal = Status(http.StatusInternalServerError, "internal server error")

// Storage and query errors directly related to database operations.
var (
	ErrNotFound             = Status(http.StatusNotFound, "object not found")
	ErrDeleted              = Status(http.StatusGone, "object has been deleted")
	ErrReadOnlyDB           = Status(http.StatusUnprocessableEntity, "cannot execute operation in readonly mode")
	ErrReadOnlyTx           = Status(http.StatusUnprocessableEntity, "cannot execute operation: transaction is read only")
	ErrClosed               = Status(http.StatusGone, "database engine has been closed")
	ErrTxClosed             = Status(http.StatusGone, "transaction has already been committed or rolled back")
	ErrAlreadyExists        = Status(http.StatusConflict, "specified key already exists")
	ErrVersionConflict      = Status(http.StatusPreconditionFailed, "latest version of the object is not the expected version")
	ErrVersionNotFound      = Status(http.StatusNotFound, "specified version of the object does not exist")
	ErrRestoreTombstone     = Status(http.StatusBadRequest, "cannot restore a version that deleted the object")
	ErrNoCollection         = Status(http.StatusNotFound, "collection with specified ID or name does not exist")
	ErrCollectionExists     = Status(http.StatusConflict, "collection with specified name already exists")
	ErrDatabaseNotFound     = Status(http.StatusNotFound, "database with specified name does not exist")
	ErrPeerNotFound         = Status(http.StatusNotFound, "peer with specified PID does not exist")
	ErrPeerExists           = Status(http.StatusConflict, "peer with specified PID already exists")
	ErrLocalPeer            = Status(http.StatusConflict, "the record of the local replica is set by its configuration and cannot be changed or deleted")
	ErrDatabaseExists       = Status(http.StatusConflict, "database with specified name already exists")
	ErrCollectionIdentifier = Status(http.StatusBadRequest, "collection identifier must be a name or ULID")
	ErrRepairCollection     = Status(http.StatusInternalServerError, "collection is malformed or incorrectly initialized requiring repair")
	ErrNotSupported         = Status(http.StatusNotImplemented, "operation not supported")
	ErrCreateID             = Status(http.StatusBadRequest, "cannot specify ID when creating new object")
	ErrIDMismatch           = Status(http.StatusBadRequest, "specified ID does not match resource ID")
	ErrNameImmutable        = Status(http.StatusBadRequest, "collection names cannot be changed")
	ErrNotInitialized       = Status(http.StatusInternalServerError, "store has not been properly initialized with system state")
	ErrSealingAlgorithm     = Status(http.StatusBadRequest, "sealing algorithm must be PLAINTEXT or a sealing algorithm such as RSA_OAEP_SHA256 or HPKE_X25519")
	ErrEncryptionAlgorithm  = Status(http.StatusBadRequest, "encryption algorithm must be PLAINTEXT or an encryption algorithm such as AES256_GCM")
	ErrSignatureAlgorithm   = Status(http.StatusBadRequest, "signature algorithm must be PLAINTEXT or a signature algorithm such as HMAC_SHA256 or ED25519")
	ErrCompressionAlgorithm = Status(http.StatusBadRequest, "unknown compression algorithm")
	ErrCompressionLevel     = Status(http.StatusBadRequest, "compression level is out of range")
)

// Index errors for collections whose indexes reject a write, an index definition, or a
// lookup.
var (
	ErrUniqueConflict      = Status(http.StatusConflict, "another object already has the value of a unique index")
	ErrUnindexableMIME     = Status(http.StatusUnsupportedMediaType, "only application/json and application/msgpack documents can be stored in a collection with indexes")
	ErrUnindexableDocument = Status(http.StatusUnprocessableEntity, "document cannot be indexed")
	ErrIndexType           = Status(http.StatusBadRequest, "only UNIQUE and INDEX indexes can be created")
	ErrIndexField          = Status(http.StatusBadRequest, "an index requires a field with a dot path name and a type that can be indexed")
	ErrDuplicateIndex      = Status(http.StatusBadRequest, "index names must be unique in a collection")
	ErrIndexImmutable      = Status(http.StatusBadRequest, "the ID, name, type, field, and ref of an index cannot be changed")
	ErrNoIndex             = Status(http.StatusNotFound, "collection does not have an index with the specified name")
	ErrIndexLookup         = Status(http.StatusBadRequest, "lookup value cannot be used with the index")
)

// Object request errors for headers and path values that cannot be parsed.
var (
	ErrInvalidETag     = Status(http.StatusBadRequest, "If-Match must be a single strong ETag of an object version such as \"8.12\"")
	ErrInvalidVersion  = Status(http.StatusBadRequest, "version must be formatted as PID.VID such as 8.12")
	ErrInvalidObjectID = Status(http.StatusBadRequest, "object ID must be a ULID")
	ErrInvalidDestroy  = Status(http.StatusBadRequest, "Honu-Destroy must be true or false")
	ErrInvalidSchema   = Status(http.StatusBadRequest, "schema version must be formatted as name@major.minor.patch such as vasp@1.2.0")
	ErrInvalidOwner    = Status(http.StatusBadRequest, "Honu-Owner must be a ULID")
	ErrInvalidGroup    = Status(http.StatusBadRequest, "Honu-Group must be a ULID")
	ErrInvalidListFlag = Status(http.StatusBadRequest, "tombstones and destroyed must be true or false")
	ErrInvalidDataFlag = Status(http.StatusBadRequest, "data must be true or false")

	ErrMissingContentType  = Status(http.StatusUnsupportedMediaType, "Content-Type is required to store the document")
	ErrInvalidContentType  = Status(http.StatusUnsupportedMediaType, "Content-Type is not a valid media type")
	ErrDocumentTooLarge    = Status(http.StatusRequestEntityTooLarge, "document is larger than the maximum document size")
	ErrStreamNotAcceptable = Status(http.StatusNotAcceptable, "streams are sent as application/honu+lani or newline-delimited application/json")
	ErrNotAcceptable       = Status(http.StatusNotAcceptable, "content type in accept header not available")
)

// Routing errors for requests that do not match a route.
var (
	ErrRouteNotFound    = Status(http.StatusNotFound, "resource not found")
	ErrMethodNotAllowed = Status(http.StatusMethodNotAllowed, "method not allowed")
)

// Access control errors
var (
	ErrAccessDenied       = Status(http.StatusForbidden, "permission denied")
	ErrInvalidCredentials = Status(http.StatusUnauthorized, "invalid username or password")
	ErrNotAuthenticated   = Status(http.StatusUnauthorized, "a valid bearer token is required to use this resource")
	ErrAuthBusy           = Status(http.StatusServiceUnavailable, "too many authentication requests are in progress, try again")
)

// User management errors
var (
	ErrUserNotFound   = Status(http.StatusNotFound, "user does not exist")
	ErrLastUser       = Status(http.StatusConflict, "the last user cannot be deleted")
	ErrUsernameLength = Status(http.StatusBadRequest, "usernames must be 3 to 64 characters long")
	ErrUsernameChar   = Status(http.StatusBadRequest, "usernames can only contain ASCII letters, digits, and the characters . _ - @")
	ErrUsernameStart  = Status(http.StatusBadRequest, "usernames must start with a letter or digit")
	ErrUsernameULID   = Status(http.StatusBadRequest, "usernames cannot be a ULID, which identifies a user by ID")
	ErrPasswordLength = Status(http.StatusBadRequest, "passwords must be at least 8 characters and at most 1024 bytes long")
)

// Backup errors
var (
	ErrBackupInProgress = Status(http.StatusTooManyRequests, "another backup is in progress, try again later")
	ErrBackupTimeout    = Status(http.StatusServiceUnavailable, "the backup did not finish within the backup timeout")
)

// Iteration Errors
var (
	ErrIterReleased = Status(http.StatusGone, "iterator has been released")
)

// Name validation errors (for databases, collections, and other restricted objects)
var (
	ErrInvalidName    = Status(http.StatusBadRequest, "identifier names must be alphanumeric or contain underscores and dashes")
	ErrEmptyName      = Status(http.StatusBadRequest, "identifier names cannot be empty")
	ErrNameChar       = Status(http.StatusBadRequest, "identifier names cannot contain spaces or punctuation")
	ErrNameDigitStart = Status(http.StatusBadRequest, "identifier names cannot start with a digit")
	ErrInvalidAddress = Status(http.StatusBadRequest, "peer addresses must be a hostname or IP address with an optional port")
	ErrReservedName   = Status(http.StatusBadRequest, "identifier name is reserved by the system")
)

// In is a helper function to check if an error is in a list of errors.
func In(err error, targets ...error) bool {
	for _, target := range targets {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// Reduce namespacing conflicts by adding error functions from the errors package.
var (
	New  = errors.New
	Fmt  = fmt.Errorf
	Is   = errors.Is
	As   = errors.As
	Join = errors.Join
)

// AsType returns the first error in the tree of err that has the type E, and reports
// whether there is one. It is errors.AsType of the standard library, which cannot be
// assigned to a variable as the functions above are because it is generic.
func AsType[E error](err error) (E, bool) {
	return errors.AsType[E](err)
}
