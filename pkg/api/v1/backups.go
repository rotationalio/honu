package api

// The values of the history query parameter of GET /v1/backup, which selects the
// version history that a backup holds.
const (
	BackupHistoryFull    = "full"    // every version, the default
	BackupHistoryNone    = "none"    // only the latest version of each object and record
	BackupHistoryRestart = "restart" // the latest versions, rewritten as version 1
)
