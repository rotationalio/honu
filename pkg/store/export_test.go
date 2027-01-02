package store

import (
	"context"

	"go.rtnl.ai/honu/pkg/auth/users"
)

// OpenNames returns the names of the databases whose stores the registry holds open, so
// that tests can check the registry without reaching its internals.
func (dbs *Databases) OpenNames() []string {
	dbs.RLock()
	defer dbs.RUnlock()

	names := make([]string, 0, len(dbs.stores))
	for name := range dbs.stores {
		names = append(names, name)
	}
	return names
}

// CopyWithContext makes a backup that the context cancels and removes it, so that
// tests can pause a copy. Backup does not copy with the context of its caller.
func (dbs *Databases) CopyWithContext(ctx context.Context, opts BackupOptions) error {
	backup, err := dbs.makeBackup(ctx, opts)
	if err != nil {
		return err
	}
	return backup.remove()
}

// PutUser writes a version of the user to the users collection of the system store and
// updates its indexes, for tests of users with more than one version.
func (s *Store) PutUser(user *users.User) error {
	tx, err := s.begin(true)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err = s.putUser(tx.Bucket(SystemUsers[:]), user); err != nil {
		return err
	}
	return tx.Commit()
}
