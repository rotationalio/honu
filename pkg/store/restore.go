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
	"time"

	"go.etcd.io/bbolt"
	berrors "go.etcd.io/bbolt/errors"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/lamport"
	"go.rtnl.ai/honu/pkg/utils"
)

const (
	// The file in the data directory that lists the databases that a restore of a whole
	// replica is moving into place. It exists until the restore is complete.
	restoreMarker = ".restore"

	// The prefix of the temporary directory that a backup is unpacked into. A database
	// name cannot contain a dot, so it cannot be a database.
	restoreDirPrefix = ".restore-"

	// The largest manifest that a restore reads.
	maxManifestSize = 16 << 20
)

// HasData reports whether the data directory holds a replica. A directory with an
// unfinished restore does not, so that the restore is run again.
func HasData(dir string) (_ bool, err error) {
	if marked, err := exists(filepath.Join(dir, restoreMarker)); err != nil || marked {
		return false, err
	}
	return exists(filepath.Join(dir, metadata.SystemDatabase, metadata.SystemDatabase+".db"))
}

// Restore restores the backup read from r, an archive written by Backup.WriteTo, into
// the data directory of the configuration, and returns its manifest. The replica that
// uses the directory must be stopped.
//
// A backup of a whole replica is only restored into a directory that has no databases,
// otherwise ErrDataNotEmpty is returned. A backup of one database is added to the
// replica in the directory, which is created if there is none; ErrDatabaseExists is
// returned if the replica has a database with its name. ErrInvalidBackup is returned
// for an archive that cannot be restored, and ErrDataInUse if another process has the
// databases open.
//
// A backup does not hold the seeds of signing keys, so the replica that opens the
// restored data creates a new key.
func Restore(ctx context.Context, conf *config.Config, r io.Reader) (manifest *BackupManifest, err error) {
	if err = conf.Validate(); err != nil {
		return nil, err
	}

	if conf.Store.ReadOnly {
		return nil, errors.ErrReadOnlyDB
	}

	dir := conf.Store.DataDir
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("could not create the data directory: %w", err)
	}

	var compressed *gzip.Reader
	if compressed, err = gzip.NewReader(r); err != nil {
		return nil, errors.Fmt("%w: %w", ErrInvalidBackup, err)
	}
	archive := tar.NewReader(compressed)

	// The manifest is read and checked before anything is written.
	if manifest, err = readManifest(archive); err != nil {
		return nil, err
	}

	whole := manifest.Database == ""
	if whole {
		if err = removeUnfinishedRestore(dir); err != nil {
			return nil, err
		}

		if err = requireNoDatabases(dir); err != nil {
			return nil, err
		}
	}

	// The databases are unpacked beside their destination, so that they can be moved
	// into place without copying them.
	var staging string
	if staging, err = os.MkdirTemp(dir, restoreDirPrefix+"*"); err != nil {
		return nil, fmt.Errorf("could not create the restore directory: %w", err)
	}
	defer os.RemoveAll(staging)

	var names []string
	if names, err = unpack(ctx, archive, manifest, staging); err != nil {
		return nil, err
	}

	// The archive ends before the gzip stream does, which is read to its end to check
	// that the whole backup arrived.
	if _, err = io.Copy(io.Discard, compressed); err != nil {
		return nil, errors.Fmt("%w: %w", ErrInvalidBackup, err)
	}

	// Each database must open before any of them is moved into place.
	for _, name := range names {
		if err = checkDatabase(conf, filepath.Join(staging, name+".db"), name == metadata.SystemDatabase); err != nil {
			return nil, errors.Fmt("%w: database %s: %w", ErrInvalidBackup, name, err)
		}
	}

	if whole {
		err = restoreReplica(dir, staging, names)
	} else {
		err = restoreDatabase(conf, filepath.Join(staging, manifest.Database+".db"), manifest.Databases[0])
	}

	if err != nil {
		return nil, err
	}
	return manifest, nil
}

// Reads the manifest, which is the first entry of the archive, and checks it.
func readManifest(archive *tar.Reader) (manifest *BackupManifest, err error) {
	var header *tar.Header
	if header, err = archive.Next(); err != nil {
		return nil, errors.Fmt("%w: %w", ErrInvalidBackup, err)
	}

	if header.Name != BackupManifestName || header.Size > maxManifestSize {
		return nil, errors.Fmt("%w: it does not start with a manifest", ErrInvalidBackup)
	}

	manifest = &BackupManifest{}
	if err = json.NewDecoder(archive).Decode(manifest); err != nil {
		return nil, errors.Fmt("%w: could not decode the manifest: %w", ErrInvalidBackup, err)
	}

	if manifest.Format != BackupFormat {
		return nil, errors.Fmt("%w: unknown format %d", ErrInvalidBackup, manifest.Format)
	}

	// Database names become paths in the data directory, so only names that the
	// replica could have created are accepted.
	seen := make(map[string]bool, len(manifest.Databases))
	for _, db := range manifest.Databases {
		if db == nil || db.Version == nil || metadata.ValidateName(db.Name) != nil || db.Name != metadata.CanonicalName(db.Name) ||
			db.Name == metadata.SystemDatabase || db.ID != DatabaseID(db.Name) || seen[db.Name] {
			return nil, errors.Fmt("%w: the manifest has an invalid database", ErrInvalidBackup)
		}
		seen[db.Name] = true
	}

	if manifest.Database != "" && (len(manifest.Databases) != 1 || manifest.Databases[0].Name != manifest.Database) {
		return nil, errors.Fmt("%w: the manifest does not describe its database", ErrInvalidBackup)
	}
	return manifest, nil
}

// Unpacks the databases of the archive into the directory, each as its name with the
// .db extension, and returns their names. The archive must have exactly the databases
// that the manifest describes.
func unpack(ctx context.Context, archive *tar.Reader, manifest *BackupManifest, dir string) (names []string, err error) {
	if manifest.Database == "" {
		names = append(names, metadata.SystemDatabase)
	}

	for _, db := range manifest.Databases {
		names = append(names, db.Name)
	}

	// Entries are matched to the expected paths, so that no other path is written.
	expected := make(map[string]string, len(names))
	for _, name := range names {
		expected[path.Join(name, name+".db")] = name
	}

	for {
		var header *tar.Header
		if header, err = archive.Next(); err == io.EOF {
			break
		} else if err != nil {
			return nil, errors.Fmt("%w: %w", ErrInvalidBackup, err)
		}

		name, ok := expected[header.Name]
		if !ok || header.Typeflag != tar.TypeReg {
			return nil, errors.Fmt("%w: unexpected entry %q", ErrInvalidBackup, header.Name)
		}
		delete(expected, header.Name)

		if err = unpackFile(ctx, archive, filepath.Join(dir, name+".db")); err != nil {
			return nil, fmt.Errorf("could not unpack database %s: %w", name, err)
		}
	}

	if len(expected) > 0 {
		return nil, errors.Fmt("%w: %d databases are missing", ErrInvalidBackup, len(expected))
	}
	return names, nil
}

// Writes the current entry of the archive to a new file.
func unpackFile(ctx context.Context, archive *tar.Reader, dst string) (err error) {
	var f *os.File
	if f, err = os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600); err != nil {
		return err
	}
	defer f.Close()

	if _, err = io.Copy(utils.NewContextWriter(ctx, f), archive); err != nil {
		return err
	}

	if err = f.Sync(); err != nil {
		return err
	}
	return f.Close()
}

// Returns an error if the file is not a database that a replica can open.
func checkDatabase(conf *config.Config, file string, system bool) (err error) {
	var store *Store
	if store, err = open(conf, file, system); err != nil {
		return err
	}
	return store.Close()
}

// Moves the databases of a whole replica from the staging directory into the data
// directory.
func restoreReplica(dir, staging string, names []string) (err error) {
	var marker []byte
	if marker, err = json.Marshal(names); err != nil {
		return err
	}

	// The marker stops a replica from starting with only some of its databases, and
	// lets a later restore remove them.
	if err = os.WriteFile(filepath.Join(dir, restoreMarker), marker, 0600); err != nil {
		return fmt.Errorf("could not write the restore marker: %w", err)
	}

	for _, name := range names {
		target := filepath.Join(dir, name)
		if err = os.MkdirAll(target, 0700); err != nil {
			return fmt.Errorf("could not create the directory of database %s: %w", name, err)
		}

		if err = os.Rename(filepath.Join(staging, name+".db"), filepath.Join(target, name+".db")); err != nil {
			return fmt.Errorf("could not restore database %s: %w", name, err)
		}
	}
	return os.Remove(filepath.Join(dir, restoreMarker))
}

// Removes the database files that a restore of a whole replica that did not finish
// moved into place.
func removeUnfinishedRestore(dir string) (err error) {
	var marker []byte
	if marker, err = os.ReadFile(filepath.Join(dir, restoreMarker)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("could not read the restore marker: %w", err)
	}

	// A marker that was not completely written was written before any file was moved.
	var names []string
	if json.Unmarshal(marker, &names) == nil {
		for _, name := range names {
			if metadata.ValidateName(name) != nil {
				continue
			}

			if err = os.Remove(filepath.Join(dir, name, name+".db")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("could not remove the unfinished restore of database %s: %w", name, err)
			}
		}
	}
	return os.Remove(filepath.Join(dir, restoreMarker))
}

// Returns ErrDataNotEmpty if any directory in the data directory holds a database.
func requireNoDatabases(dir string) (err error) {
	var entries []os.DirEntry
	if entries, err = os.ReadDir(dir); err != nil {
		return fmt.Errorf("could not read the data directory: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() || metadata.ValidateName(entry.Name()) != nil {
			continue
		}

		var found bool
		if found, err = exists(filepath.Join(dir, entry.Name(), entry.Name()+".db")); err != nil {
			return err
		}

		if found {
			return errors.Fmt("%w: it has database %s", ErrDataNotEmpty, entry.Name())
		}
	}
	return nil
}

// Adds the database in the file to the replica, with its catalog record from the
// backup. If a database with its name was dropped, the record is written as the next
// version after the tombstone.
func restoreDatabase(conf *config.Config, file string, db *metadata.Database) (err error) {
	// Opening a database that another process has open waits forever for its lock, so
	// the system database is tried first with a timeout.
	system := filepath.Join(conf.Store.DataDir, metadata.SystemDatabase, metadata.SystemDatabase+".db")
	var found bool
	if found, err = exists(system); err != nil {
		return err
	}

	if found {
		var probe *bbolt.DB
		if probe, err = bbolt.Open(system, 0600, &bbolt.Options{Timeout: time.Second}); err != nil {
			if errors.Is(err, berrors.ErrTimeout) {
				return ErrDataInUse
			}
			return fmt.Errorf("could not open the system database: %w", err)
		}

		if err = probe.Close(); err != nil {
			return err
		}
	}

	var dbs *Databases
	if dbs, err = OpenDatabases(conf); err != nil {
		return err
	}
	defer func() {
		if cerr := dbs.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	var tx *bbolt.Tx
	if tx, err = dbs.system.begin(true); err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()

	catalog := tx.Bucket(SystemDatabases[:])

	var prev *metadata.Database
	if prev, err = latestDatabaseVersion(catalog, db.Name); err != nil {
		return err
	}

	if prev != nil {
		if !prev.IsTombstone() {
			return errors.ErrDatabaseExists
		}

		var parent lamport.Scalar = prev.Version.Scalar
		db.Version = &metadata.Version{
			Scalar:  dbs.system.pid.Next(&parent),
			Region:  dbs.system.region,
			Parent:  &parent,
			Created: time.Now(),
		}
		db.Modified = db.Version.Created
	}

	if err = putDatabase(catalog, db); err != nil {
		return err
	}

	// As for Create, files left by a dropped database are removed, and the file is in
	// place before the catalog is committed.
	dir := dbs.databaseDir(db.Name)
	if err = os.RemoveAll(dir); err != nil {
		return fmt.Errorf("could not remove the files of a dropped database %s: %w", db.Name, err)
	}

	if err = os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("could not create the directory of database %s: %w", db.Name, err)
	}

	if err = os.Rename(file, dbs.databasePath(db.Name)); err != nil {
		return fmt.Errorf("could not restore database %s: %w", db.Name, err)
	}

	if err = tx.Commit(); err != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("could not add database %s to the catalog: %w", db.Name, err)
	}
	return nil
}

// Reports whether a file exists at the path.
func exists(path string) (bool, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
