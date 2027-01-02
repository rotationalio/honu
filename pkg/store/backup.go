package store

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/auth/sign"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/honu/pkg/store/users"
	"go.rtnl.ai/honu/pkg/utils"
	"go.rtnl.ai/ulid"
)

const (
	// BackupFormat is the format of the archives that Backup writes.
	BackupFormat = 1

	// BackupManifestName is the name of the manifest, the first entry of an archive.
	BackupManifestName = "manifest.json"
)

const (
	// The prefix of the temporary directories that hold backup copies in the data
	// directory. A database name cannot contain a dot, so they cannot be a database.
	backupDirPrefix = ".backup-"

	// The number of bytes of keys and values that removing history changes or copies in
	// one transaction, which bounds the memory that the transaction holds.
	backupTxSize = 16 << 20
)

// BackupOptions selects what a backup holds. The zero value is a backup of every
// database with its version history.
type BackupOptions struct {
	// Database is the name of the only database to back up. If empty, the system
	// database and every database in its catalog are backed up.
	Database string

	// NoHistory keeps only the latest version of each object and of each record, such
	// as a collection or a user. A latest version that is a tombstone or a destroy
	// marker is kept.
	NoHistory bool

	// RestartHistory rewrites the copy as if every record had just been written: the
	// latest version of each is kept as version 1 with no parent, and with the same
	// process ID and region, and records whose latest version is a tombstone or a
	// destroy marker are left out. It implies NoHistory.
	//
	// A restarted backup must not be restored into a cluster of replicas that hold the
	// original data: their versions are later than its versions, and they still have
	// the deletions that it left out.
	RestartHistory bool
}

// BackupManifest describes a backup archive. Databases are the catalog records of the
// databases in the archive, not including the system database, which is in the archive
// if Database is empty.
type BackupManifest struct {
	Format    int                  `json:"format"`
	Version   string               `json:"version"` // the version of honu that wrote the backup
	Created   time.Time            `json:"created"`
	History   bool                 `json:"history"`
	Restarted bool                 `json:"restarted,omitempty"`
	Database  string               `json:"database,omitempty"`
	Databases []*metadata.Database `json:"databases"`
}

// Backup is a consistent copy of the databases of a replica, held in a temporary
// directory until every caller that shares it has closed it. It does not hold any
// transaction or lock, so it can be written slowly without delaying the replica.
//
// Each database is consistent at the moment that it was copied; the databases are
// copied one after another. A backup does not hold the seeds of the signing keys.
type Backup struct {
	Manifest BackupManifest
	dir      string
	names    []string // the databases that were copied, in archive order

	// Set on the backups that are returned to callers, not on the one that holds the
	// copies while they are made.
	runner  *backupRunner
	job     *backupJob
	release sync.Once
}

// Backup copies the databases selected by the options, while the replica continues to
// serve reads and writes. Creating and dropping databases waits until the databases
// are copied. History is removed or restarted afterwards, in the copies, so that it
// does not affect the replica. The caller must close the backup, which removes the
// copies once no other caller shares it.
//
// Only one backup runs at a time, in its own goroutine, until every caller of it has
// closed it. A caller who asks for the same options while it runs shares it, unless
// the configuration rejects concurrent backups. ErrBackupInProgress is returned to a
// caller who cannot share it.
//
// ctx cancels this call only: the backup is canceled when every caller of it has gone.
// It is also canceled when it takes longer than the backup timeout, which returns
// ErrBackupTimeout, and by CancelBackups, which returns ErrClosed.
//
// ErrDatabaseNotFound is returned if the database in the options does not exist; the
// system database cannot be backed up on its own.
func (dbs *Databases) Backup(ctx context.Context, opts BackupOptions) (_ *Backup, err error) {
	// Options that select the same backup are made equal, so that it is shared.
	opts.Database = metadata.CanonicalName(opts.Database)
	opts.NoHistory = opts.NoHistory || opts.RestartHistory

	var job *backupJob
	for job == nil {
		if err = ctx.Err(); err != nil {
			return nil, err
		}

		var wait <-chan struct{}
		if job, wait, err = dbs.joinBackup(ctx, opts); err != nil {
			return nil, err
		}

		// A canceled backup is still stopping, so a new one cannot start yet.
		if job == nil {
			select {
			case <-wait:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}

	select {
	case <-job.done:
	case <-ctx.Done():
		dbs.backups.leave(job)
		return nil, ctx.Err()
	}

	if job.err != nil {
		dbs.backups.leave(job)
		return nil, job.err
	}

	return &Backup{
		Manifest: job.backup.Manifest,
		dir:      job.backup.dir,
		names:    job.backup.names,
		runner:   &dbs.backups,
		job:      job,
	}, nil
}

// CancelBackups cancels the running backup and refuses new ones with ErrClosed. It
// returns when the backup has stopped reading the databases. A caller that is writing
// a backup gets an error from its next write.
func (dbs *Databases) CancelBackups() {
	dbs.backups.Lock()
	dbs.backups.stopped = true
	job := dbs.backups.job
	dbs.backups.Unlock()

	if job != nil {
		job.cancel(errors.ErrClosed)
		<-job.done
	}
}

// Copies the databases selected by the options into a new backup, and removes or
// restarts their history. ctx cancels it, except while a copy is being compacted.
func (dbs *Databases) makeBackup(ctx context.Context, opts BackupOptions) (backup *Backup, err error) {
	if backup, err = dbs.copyDatabases(ctx, opts); err != nil {
		return nil, err
	}

	if opts.NoHistory || opts.RestartHistory {
		var rewrite recordFunc
		if opts.RestartHistory {
			rewrite = restartRecord
		}

		for _, name := range backup.names {
			if err = removeHistory(ctx, backup.path(name), rewrite); err != nil {
				backup.remove()
				return nil, fmt.Errorf("could not remove the history of database %s: %w", name, err)
			}
		}
	}

	// The catalog records in the manifest have the versions that the copies do.
	if opts.RestartHistory {
		for _, db := range backup.Manifest.Databases {
			restartVersion(db.Version)
		}
	}
	return backup, nil
}

// Copies the files of the databases selected by the options into a new backup, with
// all of their history.
func (dbs *Databases) copyDatabases(ctx context.Context, opts BackupOptions) (backup *Backup, err error) {
	// Keeps the catalog and the set of open stores from changing until every database
	// is copied. It is separate from the lock of the registry, so that a create or drop
	// that is waiting does not stall the requests for other databases.
	dbs.catalog.RLock()
	defer dbs.catalog.RUnlock()

	backup = &Backup{
		Manifest: BackupManifest{
			Format:    BackupFormat,
			Version:   pkg.Version(false),
			Created:   time.Now().UTC(),
			History:   !opts.NoHistory && !opts.RestartHistory,
			Restarted: opts.RestartHistory,
			Databases: make([]*metadata.Database, 0),
		},
	}
	stores := make(map[string]*Store)

	if opts.Database != "" {
		var db *metadata.Database
		if db, err = dbs.Retrieve(opts.Database); err != nil {
			return nil, err
		}

		var store *Store
		if store, err = dbs.Get(db.Name); err != nil {
			return nil, err
		}

		backup.Manifest.Database = db.Name
		backup.Manifest.Databases = append(backup.Manifest.Databases, db)
		backup.names = []string{db.Name}
		stores[db.Name] = store
	} else {
		var databases []*metadata.Database
		if databases, err = dbs.List(); err != nil {
			return nil, err
		}

		backup.names = []string{metadata.SystemDatabase}
		stores[metadata.SystemDatabase] = dbs.system

		for _, db := range databases {
			var store *Store
			if store, err = dbs.Get(db.Name); err != nil {
				return nil, fmt.Errorf("could not back up database %s: %w", db.Name, err)
			}

			backup.Manifest.Databases = append(backup.Manifest.Databases, db)
			backup.names = append(backup.names, db.Name)
			stores[db.Name] = store
		}
	}

	if backup.dir, err = os.MkdirTemp(dbs.dir, backupDirPrefix+"*"); err != nil {
		return nil, fmt.Errorf("could not create the backup directory: %w", err)
	}

	for _, name := range backup.names {
		if err = stores[name].copyTo(ctx, backup.path(name)); err != nil {
			backup.remove()
			return nil, fmt.Errorf("could not back up database %s: %w", name, err)
		}
	}
	return backup, nil
}

// Deadline returns when the backup times out, after which it cannot be written.
func (b *Backup) Deadline() time.Time {
	deadline, _ := b.job.ctx.Deadline()
	return deadline
}

// WriteTo writes the backup to w as a gzipped tar archive, which holds the manifest
// followed by the file of each database at the same path that it has in a data
// directory, e.g. reef/reef.db. It returns the number of compressed bytes written.
//
// Writing stops if the backup is canceled or times out. A write to w that has started
// is not interrupted.
func (b *Backup) WriteTo(w io.Writer) (_ int64, err error) {
	defer func() {
		if cause := context.Cause(b.job.ctx); err != nil && cause != nil {
			err = fmt.Errorf("%w: %w", cause, err)
		}
	}()

	count := utils.NewCountWriter(utils.NewContextWriter(b.job.ctx, w))
	compressed := gzip.NewWriter(count)
	archive := tar.NewWriter(compressed)

	var manifest []byte
	if manifest, err = json.MarshalIndent(b.Manifest, "", "  "); err != nil {
		return count.Count(), fmt.Errorf("could not encode the backup manifest: %w", err)
	}

	if err = archive.WriteHeader(b.header(BackupManifestName, int64(len(manifest)))); err != nil {
		return count.Count(), fmt.Errorf("could not write the backup manifest: %w", err)
	}

	if _, err = archive.Write(manifest); err != nil {
		return count.Count(), fmt.Errorf("could not write the backup manifest: %w", err)
	}

	for _, name := range b.names {
		if err = b.writeDatabase(archive, name); err != nil {
			return count.Count(), fmt.Errorf("could not write database %s to the backup: %w", name, err)
		}
	}

	// The writers are only closed on success, so that a failed archive does not have a
	// valid ending and is not mistaken for a whole backup.
	if err = archive.Close(); err != nil {
		return count.Count(), fmt.Errorf("could not finish the backup archive: %w", err)
	}

	if err = compressed.Close(); err != nil {
		return count.Count(), fmt.Errorf("could not finish the backup archive: %w", err)
	}
	return count.Count(), nil
}

// Close ends this caller's use of the backup. The last caller to close it removes the
// copies of the databases. It can be called more than once.
func (b *Backup) Close() (err error) {
	b.release.Do(func() { err = b.runner.leave(b.job) })
	return err
}

// Removes the copies of the databases.
func (b *Backup) remove() error {
	return os.RemoveAll(b.dir)
}

// Returns the path of the copy of the database with the name.
func (b *Backup) path(name string) string {
	return filepath.Join(b.dir, name+".db")
}

// Returns the header of an entry of the archive.
func (b *Backup) header(name string, size int64) *tar.Header {
	return &tar.Header{
		Name:    name,
		Size:    size,
		Mode:    0600,
		ModTime: b.Manifest.Created,
	}
}

// Writes the copy of the database with the name to the archive.
func (b *Backup) writeDatabase(archive *tar.Writer, name string) (err error) {
	var f *os.File
	if f, err = os.Open(b.path(name)); err != nil {
		return err
	}
	defer f.Close()

	var info os.FileInfo
	if info, err = f.Stat(); err != nil {
		return err
	}

	if err = archive.WriteHeader(b.header(path.Join(name, name+".db"), info.Size())); err != nil {
		return err
	}

	_, err = io.Copy(archive, f)
	return err
}

//===========================================================================
// Running Backups
//===========================================================================

// Holds the backup that is running, so that only one runs at a time.
type backupRunner struct {
	sync.Mutex
	job     *backupJob // the running backup, or nil
	stopped bool       // set by CancelBackups
}

// A backup and the callers that share it. It runs until its copies are made and every
// caller has left it.
type backupJob struct {
	opts   BackupOptions
	ctx    context.Context // done when the backup is canceled or times out
	cancel context.CancelCauseFunc
	done   chan struct{} // closed when the copies are made or have failed

	// Set before done is closed, and read only after it.
	backup *Backup
	err    error

	// Guarded by the lock of the runner.
	callers  int
	finished bool
}

// Adds a caller to the running backup, or starts a backup if none is running. If the
// running backup was canceled and has not stopped, it returns no job, and a channel
// that is closed when the caller can try again.
func (dbs *Databases) joinBackup(ctx context.Context, opts BackupOptions) (*backupJob, <-chan struct{}, error) {
	runner := &dbs.backups
	runner.Lock()
	defer runner.Unlock()

	if runner.stopped {
		return nil, nil, errors.ErrClosed
	}

	if job := runner.job; job != nil {
		switch {
		case job.ctx.Err() != nil && !job.finished:
			return nil, job.done, nil
		case job.ctx.Err() != nil:
			// It timed out and its callers have yet to close it: start another.
		case dbs.conf.Backup.RejectConcurrent || job.opts != opts:
			return nil, nil, errors.ErrBackupInProgress
		default:
			job.callers++
			return job, nil, nil
		}
	}

	// The backup outlives the call that starts it if other callers share it.
	base, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	timed, stop := context.WithTimeoutCause(base, dbs.conf.Backup.GetTimeout(), errors.ErrBackupTimeout)

	job := &backupJob{
		opts:    opts,
		ctx:     timed,
		cancel:  func(cause error) { cancel(cause); stop() },
		done:    make(chan struct{}),
		callers: 1,
	}
	runner.job = job

	go dbs.runBackup(job)
	return job, nil, nil
}

// Makes the copies of the backup and reports the result to its callers.
func (dbs *Databases) runBackup(job *backupJob) {
	defer close(job.done)
	backup, err := dbs.makeBackup(job.ctx, job.opts)

	runner := &dbs.backups
	runner.Lock()
	defer runner.Unlock()
	job.finished = true

	// Compacting cannot be interrupted, so a canceled backup can still succeed.
	if cause := context.Cause(job.ctx); cause != nil {
		if err == nil {
			backup.remove()
			backup, err = nil, cause
		} else {
			err = fmt.Errorf("%w: %w", cause, err)
		}
	}
	job.backup, job.err = backup, err

	// A failed backup, or one that every caller has left, is over.
	if err == nil && job.callers > 0 {
		return
	}

	if backup != nil {
		backup.remove()
	}

	if runner.job == job {
		runner.job = nil
	}
}

// Removes a caller from the backup. The last caller cancels it, waiting for it to
// stop, and removes its copies.
func (r *backupRunner) leave(job *backupJob) (err error) {
	r.Lock()
	job.callers--
	last, finished := job.callers == 0, job.finished
	if last {
		job.cancel(context.Canceled)
		if finished {
			if job.backup != nil {
				err = job.backup.remove()
			}

			if r.job == job {
				r.job = nil
			}
		}
	}
	r.Unlock()

	// The running goroutine removes the copies of a backup that has no callers.
	if last && !finished {
		<-job.done
	}
	return err
}

//===========================================================================
// Copying Stores
//===========================================================================

// Copies the database of the store to a new bbolt file at path, as seen by one read
// transaction.
//
// The transaction is held only for the copy to the local disk, since a write that has
// to grow the memory map of the database waits for it.
func (s *Store) copyTo(ctx context.Context, path string) (err error) {
	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	var f *os.File
	if f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600); err != nil {
		return err
	}
	defer f.Close()

	if _, err = tx.WriteTo(utils.NewContextWriter(ctx, f)); err != nil {
		// bbolt does not wrap the error of the writer, so a canceled copy is reported
		// with the error of the context.
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return err
	}
	return f.Close()
}

// Removes the history from the copy of a database at path, leaving only the latest
// version of each record, as changed by rewrite if it is not nil.
//
// The copy is pruned in place and then compacted into a new file that replaces it,
// since bbolt neither shrinks a file nor erases the pages that it frees: deleted
// records would otherwise stay readable in the backup.
func removeHistory(ctx context.Context, path string, rewrite recordFunc) (err error) {
	// The files are temporary and are read back through the page cache, so they are
	// never synced, which would compete with the replica for the disk. NoSync does not
	// cover the sync when a file grows, so NoGrowSync is also set. No one else has the
	// files, so the timeout for their locks only guards against waiting forever.
	opts := &bbolt.Options{
		Timeout:      time.Second,
		NoSync:       true,
		NoGrowSync:   true,
		NoStatistics: true,
	}

	var src *bbolt.DB
	if src, err = bbolt.Open(path, 0600, opts); err != nil {
		return err
	}
	defer src.Close()

	if err = prune(ctx, src, rewrite); err != nil {
		return err
	}

	var dst *bbolt.DB
	compacted := path + ".compact"
	if dst, err = bbolt.Open(compacted, 0600, opts); err != nil {
		return err
	}
	defer dst.Close()

	if err = bbolt.Compact(dst, src, backupTxSize); err != nil {
		return err
	}

	if err = dst.Close(); err != nil {
		return err
	}

	if err = src.Close(); err != nil {
		return err
	}

	// Compaction cannot be interrupted, so a cancel during it is reported here.
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(compacted, path)
}

// Changes the latest version of a record while its history is removed. It returns the
// key and value to store in place of it, or false to remove the record. bucket is the
// name of the bucket at the root of the file that holds the record.
type recordFunc func(bucket, key, value []byte) (newKey, newValue []byte, keep bool, err error)

// A change to make to a bucket: delete the key, and store the value at newKey if it
// is not nil.
type change struct {
	key, newKey, value []byte
}

// Deletes every version but the latest of each record in the buckets at the root of
// the database, and changes the latest version with rewrite if it is not nil. Nested
// buckets hold index entries, which only refer to latest versions, so they are left
// as they are.
func prune(ctx context.Context, db *bbolt.DB, rewrite recordFunc) (err error) {
	var buckets [][]byte
	if err = db.View(func(tx *bbolt.Tx) error {
		return tx.ForEach(func(name []byte, _ *bbolt.Bucket) error {
			buckets = append(buckets, bytes.Clone(name))
			return nil
		})
	}); err != nil {
		return err
	}

	for _, bucket := range buckets {
		// Each batch is one transaction, which bounds the memory that it holds.
		for next := []byte{}; next != nil; {
			if err = db.Update(func(tx *bbolt.Tx) (err error) {
				bkt := tx.Bucket(bucket)

				var changes []change
				if changes, next, err = pruneBatch(ctx, bkt, bucket, next, rewrite); err != nil {
					return err
				}
				return applyChanges(bkt, changes)
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// Returns the changes that prune the records of the bucket, starting at the key, and
// the key that the next batch starts at, or nil if there are no more records. A batch
// ends between records, so that it has every version of each of its records. The
// changes are collected before any is made, since a bucket cannot be changed while a
// cursor reads it, and they hold copies of the keys and values.
func pruneBatch(ctx context.Context, bkt *bbolt.Bucket, bucket, start []byte, rewrite recordFunc) (changes []change, next []byte, err error) {
	var (
		size                   int
		latestKey, latestValue []byte
	)

	// Changes the latest version of a record, once every version of it has been read.
	finish := func() error {
		if latestKey == nil || rewrite == nil {
			return nil
		}

		newKey, value, keep, err := rewrite(bucket, latestKey, latestValue)
		if err != nil {
			return err
		}

		c := change{key: bytes.Clone(latestKey)}
		if keep {
			c.newKey, c.value = newKey, value
		}
		changes = append(changes, c)
		size += len(c.key) + len(c.newKey) + len(c.value)
		return nil
	}

	cursor := bkt.Cursor()
	for key, value := cursor.Seek(start); key != nil; key, value = cursor.Next() {
		// Nested buckets have nil values, and only version keys have history.
		if value == nil || keys.Key(key).Check() != nil {
			continue
		}

		if err = ctx.Err(); err != nil {
			return nil, nil, err
		}

		if latestKey != nil {
			// Keys are sorted by record ID then by version, so a version is superseded
			// if the next key has the same ID.
			if bytes.Equal(keys.Key(key).ObjectPrefix(), keys.Key(latestKey).ObjectPrefix()) {
				changes = append(changes, change{key: bytes.Clone(latestKey)})
				size += len(latestKey)
			} else {
				if err = finish(); err != nil {
					return nil, nil, err
				}

				if size >= backupTxSize {
					return changes, bytes.Clone(key), nil
				}
			}
		}
		latestKey, latestValue = key, value
	}

	if err = finish(); err != nil {
		return nil, nil, err
	}
	return changes, nil, nil
}

// Makes the changes to the bucket. Every key is deleted before any value is stored,
// since the new key of a record can be the key of one of its older versions.
func applyChanges(bkt *bbolt.Bucket, changes []change) (err error) {
	for _, c := range changes {
		if err = bkt.Delete(c.key); err != nil {
			return err
		}
	}

	for _, c := range changes {
		if c.newKey != nil {
			if err = bkt.Put(c.newKey, c.value); err != nil {
				return err
			}
		}
	}
	return nil
}

//===========================================================================
// Cleanup
//===========================================================================

// Removes the directories of backups that were not closed, such as when the replica
// stopped while it was writing one.
func removeStaleBackups(dir string) error {
	stale, err := filepath.Glob(filepath.Join(dir, backupDirPrefix+"*"))
	if err != nil {
		return err
	}

	for _, path := range stale {
		if err = os.RemoveAll(path); err != nil {
			return err
		}
	}
	return nil
}

//===========================================================================
// Restarting History
//===========================================================================

// Restarts the history of a record, as a recordFunc. The record becomes version 1 with
// no parent, or is left out if it is a tombstone or a destroy marker. The bucket that
// holds the record determines how it is encoded: the system collections hold system
// objects of one type each, and every other bucket holds the objects of a collection.
func restartRecord(bucket, key, value []byte) (_, _ []byte, keep bool, err error) {
	var id ulid.ULID
	copy(id[:], bucket)

	var (
		version *metadata.Version
		data    object.Object
	)

	switch {
	case id == SystemCollections:
		version, data, keep, err = restartSystem(value, &metadata.Collection{}, func(c *metadata.Collection) *metadata.Version { return c.Version })
	case id == SystemDatabases:
		version, data, keep, err = restartSystem(value, &metadata.Database{}, func(db *metadata.Database) *metadata.Version { return db.Version })
	case id == SystemUsers:
		version, data, keep, err = restartSystem(value, &users.User{}, func(u *users.User) *metadata.Version { return u.Version })
	case id == SystemSigning:
		version, data, keep, err = restartSystem(value, &sign.Key{}, func(k *sign.Key) *metadata.Version { return k.Version })
	case id == SystemReplicas:
		version, data, keep, err = restartSystem(value, &metadata.Peer{}, func(p *metadata.Peer) *metadata.Version { return p.Version })
	case bytes.HasPrefix(bucket, SystemPrefix[:]):
		// A new system collection must be added here before its records can be copied.
		return nil, nil, false, fmt.Errorf("cannot restart the history of a record in system collection %s", id)
	default:
		version, data, keep, err = restartObject(value)
	}

	if err != nil || !keep {
		return nil, nil, false, err
	}

	var recordID ulid.ULID
	copy(recordID[:], keys.Key(key).ObjectPrefix())
	return keys.New(recordID, &version.Scalar), data, true, nil
}

// Restarts the version of a system object, which is decoded into record. versionOf
// returns the version of the record.
func restartSystem[T interface {
	lani.Encodable
	lani.Decodable
}](value []byte, record T, versionOf func(T) *metadata.Version) (version *metadata.Version, data object.Object, keep bool, err error) {
	if err = object.UnmarshalSystem(object.Object(value), record); err != nil {
		return nil, nil, false, fmt.Errorf("could not decode a system record: %w", err)
	}

	if version = versionOf(record); version == nil {
		return nil, nil, false, ErrNoVersion
	}

	if version.Tombstone {
		return nil, nil, false, nil
	}

	restartVersion(version)
	if data, err = object.MarshalSystem(record); err != nil {
		return nil, nil, false, fmt.Errorf("could not encode a system record: %w", err)
	}
	return version, data, true, nil
}

// Restarts the version of an object in a collection, keeping its document as it is.
func restartObject(value []byte) (version *metadata.Version, _ object.Object, keep bool, err error) {
	obj := object.Object(value)

	var meta *metadata.Metadata
	if meta, err = obj.Metadata(); err != nil {
		return nil, nil, false, fmt.Errorf("could not decode the metadata of an object: %w", err)
	}

	if meta.Version == nil {
		return nil, nil, false, ErrNoVersion
	}

	if meta.Version.Tombstone {
		return nil, nil, false, nil
	}

	var data []byte
	if data, err = obj.Data(); err != nil {
		return nil, nil, false, fmt.Errorf("could not read object %s: %w", meta.ObjectID, err)
	}

	restartVersion(meta.Version)
	if obj, err = object.Marshal(meta, data); err != nil {
		return nil, nil, false, fmt.Errorf("could not encode object %s: %w", meta.ObjectID, err)
	}
	return meta.Version, obj, true, nil
}

// Makes the version the first version of its record, written by the same replica.
func restartVersion(version *metadata.Version) {
	version.Scalar.VID = 1
	version.Parent = nil
}
