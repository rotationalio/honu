package config

import "time"

// DefaultBackupTimeout is how long a backup can take if the timeout is not set.
const DefaultBackupTimeout = time.Hour

// BackupConfig configures the backups of the replica. Only one backup runs at a time.
// A backup is running until every caller that shares it has finished with it.
//
// Timeout bounds the whole of a backup: copying the databases, removing history, and
// writing the backup to its callers. RejectConcurrent refuses a caller who asks for a
// backup while one is running, instead of sharing the running backup with them. A
// caller who asks for a backup with different options is refused either way.
type BackupConfig struct {
	Timeout          time.Duration `default:"1h" desc:"maximum time for a backup, including its download (0 uses the 1h default)"`
	RejectConcurrent bool          `split_words:"true" default:"false" desc:"refuse a caller who asks for a backup while one is running, instead of sharing it"`
}

// GetTimeout returns how long a backup can take: Timeout, or DefaultBackupTimeout if
// it is not set (for example, in a Config that is constructed directly).
func (c BackupConfig) GetTimeout() time.Duration {
	if c.Timeout == 0 {
		return DefaultBackupTimeout
	}
	return c.Timeout
}
