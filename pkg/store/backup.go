package store

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/utils"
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

	// The number of bytes of keys and values that a copy without history writes in one
	// transaction, which bounds the memory that the transaction holds.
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
}

// BackupManifest describes a backup archive. Databases are the catalog records of the
// databases in the archive, not including the system database, which is in the archive
// if Database is empty.
type BackupManifest struct {
	Format    int                  `json:"format"`
	Version   string               `json:"version"` // the version of honu that wrote the backup
	Created   time.Time            `json:"created"`
	History   bool                 `json:"history"`
	Database  string               `json:"database,omitempty"`
	Databases []*metadata.Database `json:"databases"`
}

// Backup is a consistent copy of the databases of a replica, held in a temporary
// directory until it is closed. It does not hold any transaction or lock, so it can be
// written slowly without delaying the replica.
//
// Each database is consistent at the moment that it was copied; the databases are
// copied one after another. A backup does not hold the seeds of the signing keys.
type Backup struct {
	Manifest BackupManifest
	dir      string
	names    []string // the databases that were copied, in archive order
}

// Backup copies the databases selected by the options, while the replica continues to
// serve reads and writes. Creating and dropping databases waits until the copy is
// made. The caller must close the backup to remove its copies.
//
// ErrDatabaseNotFound is returned if the database in the options does not exist; the
// system database cannot be backed up on its own. ctx cancels the copy.
func (dbs *Databases) Backup(ctx context.Context, opts BackupOptions) (backup *Backup, err error) {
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
			History:   !opts.NoHistory,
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
		if err = stores[name].copyTo(ctx, backup.path(name), opts.NoHistory); err != nil {
			backup.Close()
			return nil, fmt.Errorf("could not back up database %s: %w", name, err)
		}
	}
	return backup, nil
}

// WriteTo writes the backup to w as a gzipped tar archive, which holds the manifest
// followed by the file of each database at the same path that it has in a data
// directory, e.g. reef/reef.db. It returns the number of compressed bytes written.
func (b *Backup) WriteTo(w io.Writer) (_ int64, err error) {
	count := utils.NewCountWriter(w)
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

// Close removes the copies of the databases. It can be called more than once.
func (b *Backup) Close() error {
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
// Copying Stores
//===========================================================================

// Copies the database of the store to a new bbolt file at path, as seen by one read
// transaction. With noHistory, only the latest version of each object is copied.
//
// The transaction is held only for the copy to the local disk, since a write that has
// to grow the memory map of the database waits for it.
func (s *Store) copyTo(ctx context.Context, path string, noHistory bool) (err error) {
	var tx *bbolt.Tx
	if tx, err = s.begin(false); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	if noHistory {
		return copyLatest(ctx, tx, path)
	}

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

// Writes the buckets of the source transaction to a new bbolt file at path, keeping
// only the latest version of each object in them.
func copyLatest(ctx context.Context, src *bbolt.Tx, path string) (err error) {
	// The copy is a temporary file that is read back through the page cache, so it is
	// never synced, which would compete with the replica for the disk. NoSync does not
	// cover the sync when the file grows, so NoGrowSync is also set. The file is new,
	// so the timeout for its lock only guards against waiting forever.
	opts := &bbolt.Options{
		Timeout:      time.Second,
		NoSync:       true,
		NoGrowSync:   true,
		NoStatistics: true,
	}

	// Open the destination database
	var db *bbolt.DB
	if db, err = bbolt.Open(path, 0600, opts); err != nil {
		return err
	}
	defer db.Close()

	dst := &batchWriter{ctx: ctx, db: db}
	defer dst.rollback()

	// Execute a function for each bucket at the root level.
	err = src.ForEach(func(bucketName []byte, bkt *bbolt.Bucket) error {
		if err := dst.setSequence(bkt.Sequence(), bucketName); err != nil {
			return err
		}

		// Keys are sorted by object ID then by version, so the latest version of an
		// object is the last key with its ID.
		var latestKey, latestValue []byte
		flush := func() error {
			if latestKey == nil {
				return nil
			}
			key := latestKey
			latestKey = nil
			return dst.put(bucketName, key, latestValue)
		}

		cursor := bkt.Cursor()
		for key, value := cursor.First(); key != nil; key, value = cursor.Next() {
			// Nested buckets hold index entries, which only refer to latest versions,
			// so they are copied whole.
			if value == nil {
				if err := flush(); err != nil {
					return err
				}

				if err := dst.copyBucket(bucketName, bkt.Bucket(key), key); err != nil {
					return err
				}
				continue
			}

			version := keys.Key(key).Check() == nil
			if latestKey != nil && (!version || string(keys.Key(key).ObjectPrefix()) != string(keys.Key(latestKey).ObjectPrefix())) {
				if err := flush(); err != nil {
					return err
				}
			}

			if !version {
				if err := dst.put(bucketName, key, value); err != nil {
					return err
				}
				continue
			}
			latestKey, latestValue = key, value
		}
		return flush()
	})

	if err != nil {
		return err
	}

	if err = dst.commit(); err != nil {
		return err
	}
	return db.Close()
}

// Writes keys to the buckets of a bbolt file in a series of transactions. Buckets are
// identified by their path of names from the root, so that they can be found again in
// the next transaction.
type batchWriter struct {
	ctx  context.Context
	db   *bbolt.DB
	tx   *bbolt.Tx
	size int
}

// Returns a bucket of the file, starting a transaction if needed and creating any
// bucket that does not exist. bucket is the name of a bucket at the root of the file,
// and each of the nested names is a bucket inside the one before it. For example, open(clct) is
// the bucket of a collection, and open(clct, idx) is the bucket of one of its indexes,
// which is nested in the collection's bucket.
func (w *batchWriter) open(bucket []byte, nested ...[]byte) (bkt *bbolt.Bucket, err error) {
	if w.tx == nil {
		if w.tx, err = w.db.Begin(true); err != nil {
			return nil, err
		}
	}

	if bkt, err = w.tx.CreateBucketIfNotExists(bucket); err != nil {
		return nil, err
	}

	for _, bucket = range nested {
		if bkt, err = bkt.CreateBucketIfNotExists(bucket); err != nil {
			return nil, err
		}
	}

	// Keys are written in order, so pages can be filled completely.
	bkt.FillPercent = 1.0
	return bkt, nil
}

// Sets the sequence of a bucket, named as for open, to that of its source bucket. The
// bucket is created if it does not exist, so that a bucket with no keys is copied too.
func (w *batchWriter) setSequence(sequence uint64, bucket []byte, nested ...[]byte) (err error) {
	var bkt *bbolt.Bucket
	if bkt, err = w.open(bucket, nested...); err != nil {
		return err
	}
	return bkt.SetSequence(sequence)
}

// Writes the key to a bucket, named as for open, and commits the transaction when it
// is full.
func (w *batchWriter) put(bucket, key, value []byte, nested ...[]byte) (err error) {
	if err = w.ctx.Err(); err != nil {
		return err
	}

	var bkt *bbolt.Bucket
	if bkt, err = w.open(bucket, nested...); err != nil {
		return err
	}

	if err = bkt.Put(key, value); err != nil {
		return err
	}

	if w.size += len(key) + len(value); w.size >= backupTxSize {
		return w.commit()
	}
	return nil
}

// Copies every key and nested bucket of the source bucket to a bucket, named as for
// open.
func (w *batchWriter) copyBucket(bucket []byte, src *bbolt.Bucket, nested ...[]byte) (err error) {
	if err = w.setSequence(src.Sequence(), bucket, nested...); err != nil {
		return err
	}

	return src.ForEach(func(key, value []byte) error {
		if value == nil {
			// The slice is clipped so that sibling buckets do not share its array.
			return w.copyBucket(bucket, src.Bucket(key), append(slices.Clip(nested), key)...)
		}
		return w.put(bucket, key, value, nested...)
	})
}

// Commits the open transaction, if there is one.
func (w *batchWriter) commit() error {
	if w.tx == nil {
		return nil
	}

	tx := w.tx
	w.tx, w.size = nil, 0
	return tx.Commit()
}

// Rolls back the open transaction, if there is one.
func (w *batchWriter) rollback() {
	if w.tx != nil {
		w.tx.Rollback()
		w.tx = nil
	}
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
