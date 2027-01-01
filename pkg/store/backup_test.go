package store_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

func TestBackup(t *testing.T) {
	t.Run("WholeReplica", func(t *testing.T) {
		dir := t.TempDir()
		dbs := openDatabases(t, dir)
		ids := createBackupData(t, dbs, "reef")
		createBackupData(t, dbs, "lagoon")

		manifest, restored := takeBackup(t, dbs, store.BackupOptions{})
		require.Equal(t, store.BackupFormat, manifest.Format, "expected the format of the archive")
		require.True(t, manifest.History, "expected the history to be kept by default")
		require.Empty(t, manifest.Database, "expected a backup of the whole replica")
		require.ElementsMatch(t, []string{"reef", "lagoon"}, databaseNames(manifest), "expected both databases in the manifest")
		require.FileExists(t, filepath.Join(restored, "honu", "honu.db"), "expected the system database")
		require.NoDirExists(t, filepath.Join(restored, "honu", "secret"), "expected no signing seeds")

		copied := openDatabases(t, restored)
		listed, err := copied.List()
		require.NoError(t, err, "could not list the databases of the copy")
		require.Len(t, listed, 2, "expected the catalog to be copied")

		requireBackupData(t, copied, "reef", ids, 2)

		leftover, err := filepath.Glob(filepath.Join(dir, ".backup-*"))
		require.NoError(t, err, "could not search the data directory")
		require.Empty(t, leftover, "expected closing the backup to remove its copies")
	})

	t.Run("NoHistory", func(t *testing.T) {
		dbs := openDatabases(t, t.TempDir())
		ids := createBackupData(t, dbs, "reef")

		reef, err := dbs.Get("reef")
		require.NoError(t, err, "could not get the reef database")
		require.NoError(t, reef.Update(func(tx *store.Tx) error {
			c, err := tx.Collection("turtles")
			if err != nil {
				return err
			}
			return c.Delete(ids[0])
		}), "could not delete an object")

		manifest, restored := takeBackup(t, dbs, store.BackupOptions{NoHistory: true})
		require.False(t, manifest.History, "expected the manifest to say that there is no history")

		copied, err := openDatabases(t, restored).Get("reef")
		require.NoError(t, err, "could not get the copy of the reef database")
		require.NoError(t, copied.View(func(tx *store.Tx) error {
			c, err := tx.Collection("turtles")
			require.NoError(t, err, "expected the collection to be copied")

			for i, id := range ids {
				require.Equal(t, 1, countVersions(t, c, id), "expected only the latest version of object %d", i)
				require.Equal(t, i != 0, c.Exists(id), "expected the deleted object to stay a tombstone")
			}

			found, err := c.Lookup("tag", "tag-1-updated")
			require.NoError(t, err, "could not look up the index")
			require.Equal(t, []ulid.ULID{ids[1]}, found, "expected the index entries to be copied")
			return nil
		}), "could not read the copy")
	})

	t.Run("OneDatabase", func(t *testing.T) {
		dbs := openDatabases(t, t.TempDir())
		createBackupData(t, dbs, "reef")
		createBackupData(t, dbs, "lagoon")

		manifest, restored := takeBackup(t, dbs, store.BackupOptions{Database: "REEF"})
		require.Equal(t, "reef", manifest.Database, "expected the canonical name of the database")
		require.Equal(t, []string{"reef"}, databaseNames(manifest), "expected only the catalog record of the database")
		require.FileExists(t, filepath.Join(restored, "reef", "reef.db"), "expected the database")
		require.NoDirExists(t, filepath.Join(restored, "honu"), "expected no system database")
		require.NoDirExists(t, filepath.Join(restored, "lagoon"), "expected no other database")
	})

	t.Run("UnknownDatabase", func(t *testing.T) {
		dbs := openDatabases(t, t.TempDir())
		for _, name := range []string{"reef", "honu"} {
			backup, err := dbs.Backup(context.Background(), store.BackupOptions{Database: name})
			require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected no backup of %q", name)
			require.Nil(t, backup, "expected no backup of %q", name)
		}
	})

	t.Run("Canceled", func(t *testing.T) {
		dir := t.TempDir()
		dbs := openDatabases(t, dir)
		createBackupData(t, dbs, "reef")

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		for _, opts := range []store.BackupOptions{{}, {NoHistory: true}} {
			_, err := dbs.Backup(ctx, opts)
			require.ErrorIs(t, err, context.Canceled, "expected the copy to be canceled")
		}

		leftover, err := filepath.Glob(filepath.Join(dir, ".backup-*"))
		require.NoError(t, err, "could not search the data directory")
		require.Empty(t, leftover, "expected a failed backup to remove its copies")
	})

	t.Run("StaleCopiesRemoved", func(t *testing.T) {
		dir := t.TempDir()
		stale := filepath.Join(dir, ".backup-stale")
		require.NoError(t, os.MkdirAll(stale, 0700), "could not create a stale directory")

		openDatabases(t, dir)
		require.NoDirExists(t, stale, "expected opening the registry to remove unfinished backups")
	})
}

// A backup taken while objects are written opens, and every object in it is found by
// its value in the index.
func TestBackupDuringWrites(t *testing.T) {
	for _, opts := range []store.BackupOptions{{}, {NoHistory: true}} {
		t.Run(fmt.Sprintf("NoHistory=%t", opts.NoHistory), func(t *testing.T) {
			dbs := openDatabases(t, t.TempDir())
			createBackupData(t, dbs, "reef")
			reef, err := dbs.Get("reef")
			require.NoError(t, err, "could not get the reef database")

			var wg sync.WaitGroup
			done := make(chan struct{})
			written := make(chan struct{}, 1)
			var writeErr error

			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; ; i++ {
					select {
					case <-done:
						return
					default:
					}

					if writeErr = reef.Update(func(tx *store.Tx) error {
						c, err := tx.Collection("turtles")
						if err != nil {
							return err
						}
						meta := &metadata.Metadata{MIME: "application/json"}
						return c.Create(meta, fmt.Appendf(nil, `{"tag": "write-%d"}`, i))
					}); writeErr != nil {
						return
					}

					select {
					case written <- struct{}{}:
					default:
					}
				}
			}()

			<-written
			_, restored := takeBackup(t, dbs, opts)
			close(done)
			wg.Wait()
			require.NoError(t, writeErr, "expected writes to continue during the backup")

			copied, err := openDatabases(t, restored).Get("reef")
			require.NoError(t, err, "could not get the copy of the reef database")
			require.NoError(t, copied.View(func(tx *store.Tx) error {
				c, err := tx.Collection("turtles")
				require.NoError(t, err, "expected the collection to be copied")

				indexed, err := c.LookupRange("tag", nil, nil)
				require.NoError(t, err, "could not read the index")

				var stored []ulid.ULID
				iter := c.List(nil)
				defer iter.Release()
				for iter.Next() {
					stored = append(stored, iter.Key().ObjectID())
				}
				require.NoError(t, iter.Error(), "expected every object to be readable")
				require.ElementsMatch(t, stored, indexed, "expected the index to match the objects")
				return nil
			}), "could not read the copy")
		})
	}
}

// Dropping a database waits for a backup to copy it, and does not stall the requests
// for other databases while it waits.
func TestBackupBlocksDrop(t *testing.T) {
	dbs := openDatabases(t, t.TempDir())
	createBackupData(t, dbs, "reef")

	ctx := &pausedContext{Context: context.Background(), paused: make(chan struct{}), resume: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		backup, err := dbs.Backup(ctx, store.BackupOptions{})
		if err == nil {
			backup.Close()
		}
		result <- err
	}()
	<-ctx.paused

	dropped := make(chan error, 1)
	go func() { dropped <- dbs.Drop("reef") }()

	select {
	case <-dropped:
		t.Fatal("expected the drop to wait for the backup")
	case <-time.After(100 * time.Millisecond):
	}

	_, err := dbs.Get("reef")
	require.NoError(t, err, "expected the database to be served while the drop waits")

	close(ctx.resume)
	require.NoError(t, <-result, "expected the backup to finish")
	require.NoError(t, <-dropped, "expected the drop to finish after the backup")
}

// A context that pauses the first caller of Err until it is resumed, which holds a
// backup in the middle of a copy.
type pausedContext struct {
	context.Context
	once   sync.Once
	paused chan struct{}
	resume chan struct{}
}

func (c *pausedContext) Err() error {
	c.once.Do(func() {
		close(c.paused)
		<-c.resume
	})
	return nil
}

// Creates a database with a turtles collection that has a tag index and two objects,
// each with two versions, and returns the IDs of the objects.
func createBackupData(t *testing.T, dbs *store.Databases, name string) (ids []ulid.ULID) {
	t.Helper()
	require.NoError(t, dbs.Create(&metadata.Database{Name: name}), "could not create the database")

	db, err := dbs.Get(name)
	require.NoError(t, err, "could not get the database")
	require.NoError(t, db.New(&metadata.Collection{
		Name:    "turtles",
		Indexes: []*metadata.Index{{Name: "tag", Type: metadata.INDEX, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}},
	}), "could not create the collection")

	require.NoError(t, db.Update(func(tx *store.Tx) error {
		c, err := tx.Collection("turtles")
		if err != nil {
			return err
		}

		for i := range 2 {
			meta := &metadata.Metadata{MIME: "application/json"}
			if err = c.Create(meta, fmt.Appendf(nil, `{"tag": "tag-%d"}`, i)); err != nil {
				return err
			}

			if err = c.Update(meta, fmt.Appendf(nil, `{"tag": "tag-%d-updated"}`, i), nil); err != nil {
				return err
			}
			ids = append(ids, meta.ObjectID)
		}
		return nil
	}), "could not write the objects")
	return ids
}

// Requires that the database has the objects with the number of versions, and that
// each is found by its value in the index.
func requireBackupData(t *testing.T, dbs *store.Databases, name string, ids []ulid.ULID, versions int) {
	t.Helper()
	db, err := dbs.Get(name)
	require.NoError(t, err, "could not get the database")

	require.NoError(t, db.View(func(tx *store.Tx) error {
		c, err := tx.Collection("turtles")
		require.NoError(t, err, "expected the collection to be copied")

		for i, id := range ids {
			require.Equal(t, versions, countVersions(t, c, id), "unexpected versions of object %d", i)

			found, err := c.Lookup("tag", fmt.Sprintf("tag-%d-updated", i))
			require.NoError(t, err, "could not look up the index")
			require.Equal(t, []ulid.ULID{id}, found, "expected the index entry of object %d", i)
		}
		return nil
	}), "could not read the database")
}

// Returns the number of stored versions of the object.
func countVersions(t *testing.T, c *store.Collection, id ulid.ULID) (n int) {
	t.Helper()
	iter := c.Versions(id)
	defer iter.Release()
	for iter.Next() {
		n++
	}
	require.NoError(t, iter.Error(), "could not read the versions")
	return n
}

// Takes a backup, unpacks its archive into a new directory, and returns the manifest
// and the directory.
func takeBackup(t *testing.T, dbs *store.Databases, opts store.BackupOptions) (manifest store.BackupManifest, dir string) {
	t.Helper()
	backup, err := dbs.Backup(context.Background(), opts)
	require.NoError(t, err, "could not take the backup")

	var buf bytes.Buffer
	n, err := backup.WriteTo(&buf)
	require.NoError(t, err, "could not write the backup")
	require.Equal(t, int64(buf.Len()), n, "expected the number of bytes written")
	require.NoError(t, backup.Close(), "could not close the backup")

	compressed, err := gzip.NewReader(&buf)
	require.NoError(t, err, "expected a gzipped archive")

	dir = t.TempDir()
	archive := tar.NewReader(compressed)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			return manifest, dir
		}
		require.NoError(t, err, "could not read the archive")

		if header.Name == store.BackupManifestName {
			require.NoError(t, json.NewDecoder(archive).Decode(&manifest), "could not decode the manifest")
			continue
		}

		path := filepath.Join(dir, filepath.FromSlash(header.Name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700), "could not create the directory")

		data, err := io.ReadAll(archive)
		require.NoError(t, err, "could not read the entry")
		require.NoError(t, os.WriteFile(path, data, 0600), "could not write the entry")
	}
}

// Returns the names of the databases in the manifest.
func databaseNames(manifest store.BackupManifest) (names []string) {
	for _, db := range manifest.Databases {
		names = append(names, db.Name)
	}
	return names
}
