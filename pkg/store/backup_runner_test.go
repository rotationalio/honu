package store

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/x/region"
)

// Backups that are still copying. The tests hold the catalog lock, which the copy
// waits for, so that the backup stays running until they release it.
func TestRunningBackup(t *testing.T) {
	setup := func(t *testing.T, backups config.BackupConfig) (*Databases, string) {
		dir := t.TempDir()
		dbs, err := OpenDatabases(&config.Config{
			PID:    1,
			Region: region.GCP_US_EAST_1B,
			Store:  config.StoreConfig{DataDir: dir},
			Backup: backups,
		})
		require.NoError(t, err, "could not open the registry")
		t.Cleanup(func() { dbs.Close() })
		return dbs, dir
	}

	type result struct {
		backup *Backup
		err    error
	}
	start := func(ctx context.Context, dbs *Databases) <-chan result {
		results := make(chan result, 1)
		go func() {
			backup, err := dbs.Backup(ctx, BackupOptions{})
			results <- result{backup, err}
		}()
		return results
	}

	running := func(dbs *Databases) (*backupJob, int) {
		dbs.backups.Lock()
		defer dbs.backups.Unlock()
		if dbs.backups.job == nil {
			return nil, 0
		}
		return dbs.backups.job, dbs.backups.job.callers
	}

	// Waits until the running backup has the number of callers.
	await := func(t *testing.T, dbs *Databases, callers int) *backupJob {
		require.Eventually(t, func() bool {
			_, n := running(dbs)
			return n == callers
		}, 5*time.Second, time.Millisecond, "expected the backup to have %d callers", callers)
		job, _ := running(dbs)
		return job
	}

	requireNoCopies := func(t *testing.T, dir string) {
		t.Helper()
		leftover, err := filepath.Glob(filepath.Join(dir, backupDirPrefix+"*"))
		require.NoError(t, err, "could not search the data directory")
		require.Empty(t, leftover, "expected the copies to be removed")
	}

	t.Run("OneCallerLeaves", func(t *testing.T) {
		dbs, dir := setup(t, config.BackupConfig{})
		dbs.catalog.Lock()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		leaving := start(ctx, dbs)
		await(t, dbs, 1)
		staying := start(context.Background(), dbs)
		job := await(t, dbs, 2)

		cancel()
		require.ErrorIs(t, (<-leaving).err, context.Canceled, "expected the caller that left to be canceled")
		require.NoError(t, job.ctx.Err(), "expected the backup to run for the other caller")

		dbs.catalog.Unlock()
		res := <-staying
		require.NoError(t, res.err, "expected the other caller to get the backup")
		_, err := res.backup.WriteTo(io.Discard)
		require.NoError(t, err, "could not write the backup")
		require.NoError(t, res.backup.Close(), "could not close the backup")
		requireNoCopies(t, dir)
	})

	t.Run("EveryCallerLeaves", func(t *testing.T) {
		dbs, dir := setup(t, config.BackupConfig{})
		dbs.catalog.Lock()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		leaving := start(ctx, dbs)
		job := await(t, dbs, 1)

		cancel()
		<-job.ctx.Done()

		// A new caller waits for the canceled backup to stop before starting another.
		next := start(context.Background(), dbs)
		time.Sleep(50 * time.Millisecond)
		current, _ := running(dbs)
		require.Same(t, job, current, "expected only one backup to run at a time")

		dbs.catalog.Unlock()
		require.ErrorIs(t, (<-leaving).err, context.Canceled, "expected the caller to be canceled")

		res := <-next
		require.NoError(t, res.err, "expected a new backup")
		require.NoError(t, res.backup.Close(), "could not close the backup")
		requireNoCopies(t, dir)
	})

	t.Run("CancelBackups", func(t *testing.T) {
		dbs, dir := setup(t, config.BackupConfig{})
		dbs.catalog.Lock()

		results := start(context.Background(), dbs)
		job := await(t, dbs, 1)

		canceled := make(chan struct{})
		go func() {
			dbs.CancelBackups()
			close(canceled)
		}()
		<-job.ctx.Done()

		dbs.catalog.Unlock()
		require.ErrorIs(t, (<-results).err, errors.ErrClosed, "expected the backup to be canceled")
		<-canceled

		_, err := dbs.Backup(context.Background(), BackupOptions{})
		require.ErrorIs(t, err, errors.ErrClosed, "expected new backups to be refused")
		requireNoCopies(t, dir)
	})

	t.Run("Timeout", func(t *testing.T) {
		dbs, dir := setup(t, config.BackupConfig{Timeout: 10 * time.Millisecond})
		dbs.catalog.Lock()

		results := start(context.Background(), dbs)
		job := await(t, dbs, 1)
		<-job.ctx.Done()

		dbs.catalog.Unlock()
		require.ErrorIs(t, (<-results).err, errors.ErrBackupTimeout, "expected the copy to time out")
		requireNoCopies(t, dir)
	})
}
