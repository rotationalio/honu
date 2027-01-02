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
	"go.etcd.io/bbolt"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/keys"
	"go.rtnl.ai/honu/pkg/store/lamport"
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

// Only one backup runs at a time, until every caller of it has closed it.
func TestSharedBackup(t *testing.T) {
	open := func(t *testing.T, backups config.BackupConfig) (*store.Databases, string) {
		dir := t.TempDir()
		conf := databasesConfig(dir)
		conf.Backup = backups

		dbs, err := store.OpenDatabases(&conf)
		require.NoError(t, err, "could not open the registry")
		t.Cleanup(func() { dbs.Close() })
		createBackupData(t, dbs, "reef")
		return dbs, dir
	}

	take := func(t *testing.T, dbs *store.Databases, opts store.BackupOptions) *store.Backup {
		backup, err := dbs.Backup(context.Background(), opts)
		require.NoError(t, err, "could not take the backup")
		t.Cleanup(func() { backup.Close() })
		return backup
	}

	copies := func(t *testing.T, dir string) []string {
		found, err := filepath.Glob(filepath.Join(dir, ".backup-*"))
		require.NoError(t, err, "could not search the data directory")
		return found
	}

	t.Run("Shared", func(t *testing.T) {
		dbs, dir := open(t, config.BackupConfig{})
		first := take(t, dbs, store.BackupOptions{Database: "reef", RestartHistory: true})
		second := take(t, dbs, store.BackupOptions{Database: "REEF", RestartHistory: true, NoHistory: true})
		require.Equal(t, first.Manifest.Created, second.Manifest.Created, "expected the callers to share a backup")
		require.Len(t, copies(t, dir), 1, "expected one set of copies")

		require.NoError(t, first.Close(), "could not close the first backup")
		require.NoError(t, first.Close(), "expected closing twice to do nothing")
		_, err := second.WriteTo(io.Discard)
		require.NoError(t, err, "expected the copies to remain for the other caller")

		require.NoError(t, second.Close(), "could not close the second backup")
		require.Empty(t, copies(t, dir), "expected the last caller to remove the copies")

		third := take(t, dbs, store.BackupOptions{Database: "reef"})
		require.True(t, third.Manifest.Created.After(second.Manifest.Created), "expected a new backup")
	})

	t.Run("DifferentOptions", func(t *testing.T) {
		dbs, _ := open(t, config.BackupConfig{})
		running := take(t, dbs, store.BackupOptions{})

		for _, opts := range []store.BackupOptions{{Database: "reef"}, {NoHistory: true}, {RestartHistory: true}} {
			_, err := dbs.Backup(context.Background(), opts)
			require.ErrorIs(t, err, errors.ErrBackupInProgress, "expected %+v to be refused", opts)
		}

		require.NoError(t, running.Close(), "could not close the backup")
		take(t, dbs, store.BackupOptions{NoHistory: true})
	})

	t.Run("RejectConcurrent", func(t *testing.T) {
		dbs, _ := open(t, config.BackupConfig{RejectConcurrent: true})
		running := take(t, dbs, store.BackupOptions{})

		_, err := dbs.Backup(context.Background(), store.BackupOptions{})
		require.ErrorIs(t, err, errors.ErrBackupInProgress, "expected a second caller to be refused")

		require.NoError(t, running.Close(), "could not close the backup")
		take(t, dbs, store.BackupOptions{})
	})

	// A failed backup does not stay running.
	t.Run("Failed", func(t *testing.T) {
		dbs, _ := open(t, config.BackupConfig{RejectConcurrent: true})
		_, err := dbs.Backup(context.Background(), store.BackupOptions{Database: "missing"})
		require.ErrorIs(t, err, errors.ErrDatabaseNotFound, "expected no backup")
		take(t, dbs, store.BackupOptions{})
	})

	t.Run("CanceledWhileWriting", func(t *testing.T) {
		dbs, dir := open(t, config.BackupConfig{})
		backup := take(t, dbs, store.BackupOptions{})

		dbs.CancelBackups()
		_, err := backup.WriteTo(io.Discard)
		require.ErrorIs(t, err, errors.ErrClosed, "expected writing to stop")

		require.NoError(t, backup.Close(), "could not close the backup")
		require.Empty(t, copies(t, dir), "expected the copies to be removed")
	})

	// The timeout covers writing the backup, and a timed out backup that has not been
	// closed does not block the next one.
	t.Run("TimeoutWhileWriting", func(t *testing.T) {
		dbs, dir := open(t, config.BackupConfig{Timeout: 2 * time.Second, RejectConcurrent: true})
		backup := take(t, dbs, store.BackupOptions{})

		require.Eventually(t, func() bool {
			_, err := backup.WriteTo(io.Discard)
			return errors.Is(err, errors.ErrBackupTimeout)
		}, 10*time.Second, 50*time.Millisecond, "expected writing to time out")

		next := take(t, dbs, store.BackupOptions{})
		require.NoError(t, backup.Close(), "could not close the timed out backup")
		_, err := next.WriteTo(io.Discard)
		require.NoError(t, err, "expected the next backup to keep its copies")

		require.NoError(t, next.Close(), "could not close the next backup")
		require.Empty(t, copies(t, dir), "expected the copies to be removed")
	})
}

// Dropping a database waits for a backup to copy it, and does not stall the requests
// for other databases while it waits.
func TestBackupBlocksDrop(t *testing.T) {
	dbs := openDatabases(t, t.TempDir())
	createBackupData(t, dbs, "reef")

	ctx := &pausedContext{Context: context.Background(), paused: make(chan struct{}), resume: make(chan struct{})}
	result := make(chan error, 1)
	go func() { result <- dbs.CopyWithContext(ctx, store.BackupOptions{}) }()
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

//===========================================================================
// Restarting and Removing History
//===========================================================================

func TestBackupRestartHistory(t *testing.T) {
	// A replica with later versions, deletions, and drops of every kind of record.
	setup := func(t *testing.T) (dbs *store.Databases, ids []ulid.ULID) {
		conf := databasesConfig(t.TempDir())
		conf.Auth.AdminUsername, conf.Auth.AdminPassword = "admin", "supersecret"

		dbs, err := store.OpenDatabases(&conf)
		require.NoError(t, err, "could not open the registry")
		t.Cleanup(func() { dbs.Close() })

		ids = createBackupData(t, dbs, "reef")

		// A database that was dropped and created again has a later version.
		createBackupData(t, dbs, "lagoon")
		require.NoError(t, dbs.Drop("lagoon"), "could not drop the database")
		require.NoError(t, dbs.Create(&metadata.Database{Name: "lagoon"}), "could not create the database again")
		require.NoError(t, dbs.Create(&metadata.Database{Name: "atoll"}), "could not create the database")
		require.NoError(t, dbs.Drop("atoll"), "could not drop the database")

		reef, err := dbs.Get("reef")
		require.NoError(t, err, "could not get the reef database")
		require.NoError(t, reef.New(&metadata.Collection{Name: "eels"}), "could not create a collection")
		require.NoError(t, reef.Drop("eels"), "could not drop a collection")

		// A third object is destroyed, and the first is deleted.
		require.NoError(t, reef.Update(func(tx *store.Tx) error {
			c, err := tx.Collection("turtles")
			if err != nil {
				return err
			}

			meta := &metadata.Metadata{MIME: "application/json"}
			if err = c.Create(meta, []byte(`{"tag": "destroyed"}`)); err != nil {
				return err
			}
			ids = append(ids, meta.ObjectID)

			if err = c.Destroy(meta.ObjectID); err != nil {
				return err
			}
			return c.Delete(ids[0])
		}), "could not delete and destroy objects")

		// One peer has two versions and another is deleted.
		system := dbs.System()
		require.NoError(t, system.CreatePeer(testPeer(2)), "could not create a peer")
		require.NoError(t, system.UpdatePeer(testPeer(2)), "could not update the peer")
		require.NoError(t, system.CreatePeer(testPeer(3)), "could not create a peer")
		require.NoError(t, system.DeletePeer(3), "could not delete the peer")
		return dbs, ids
	}

	dbs, ids := setup(t)
	manifest, restored := takeBackup(t, dbs, store.BackupOptions{RestartHistory: true})
	require.True(t, manifest.Restarted, "expected the manifest to say that the history was restarted")
	require.False(t, manifest.History, "expected no history")
	require.ElementsMatch(t, []string{"reef", "lagoon"}, databaseNames(manifest), "expected only the live databases")
	for _, db := range manifest.Databases {
		require.Equal(t, lamport.Scalar{PID: uint32(testPID), VID: 1}, db.Version.Scalar, "expected the version of %s in the manifest to restart", db.Name)
		require.Nil(t, db.Version.Parent, "expected no parent of %s", db.Name)
	}

	t.Run("EveryRecord", func(t *testing.T) {
		for _, name := range []string{"honu", "reef", "lagoon"} {
			requireRestarted(t, filepath.Join(restored, name, name+".db"))
		}
	})

	t.Run("Data", func(t *testing.T) {
		copied := openDatabases(t, restored)
		listed, err := copied.List()
		require.NoError(t, err, "could not list the databases")
		require.Len(t, listed, 2, "expected the live databases")

		admin, err := copied.System().FindUser("admin")
		require.NoError(t, err, "expected the user to be copied")
		require.Equal(t, uint64(1), admin.Version.Scalar.VID, "expected the version of the user to restart")

		peers, err := copied.System().Peers()
		require.NoError(t, err, "could not list the peers")
		require.Equal(t, []uint32{2}, peerPIDs(peers), "expected the peer that was not deleted")
		require.Equal(t, uint64(1), peers[0].Version.Scalar.VID, "expected the version of the peer to restart")

		reef, err := copied.Get("reef")
		require.NoError(t, err, "could not get the reef database")

		collections, err := reef.Collections()
		require.NoError(t, err, "could not list the collections")
		require.Len(t, collections, 1, "expected the dropped collection to be left out")

		require.NoError(t, reef.Update(func(tx *store.Tx) error {
			c, err := tx.Collection("turtles")
			require.NoError(t, err, "expected the collection to be copied")
			require.False(t, c.Has(ids[0]), "expected the deleted object to be left out")
			require.False(t, c.Has(ids[2]), "expected the destroyed object to be left out")

			obj, err := c.Retrieve(ids[1], nil)
			require.NoError(t, err, "could not retrieve the object")
			data, err := obj.Data()
			require.NoError(t, err, "could not read the object")
			require.JSONEq(t, `{"tag": "tag-1-updated"}`, string(data), "expected the latest document")

			meta, err := obj.Metadata()
			require.NoError(t, err, "could not decode the metadata")
			require.Equal(t, "application/json", meta.MIME, "expected the metadata to be kept")

			found, err := c.Lookup("tag", "tag-1-updated")
			require.NoError(t, err, "could not look up the index")
			require.Equal(t, []ulid.ULID{ids[1]}, found, "expected the index entry")

			// The restarted history continues from version 1.
			require.NoError(t, c.Update(meta, []byte(`{"tag": "again"}`), nil), "could not update the object")
			require.Equal(t, uint64(2), meta.Version.Scalar.VID, "expected the next version")
			return nil
		}), "could not use the copy")
	})

	t.Run("LiveDatabaseUnchanged", func(t *testing.T) {
		reef, err := dbs.Get("reef")
		require.NoError(t, err, "could not get the reef database")
		require.NoError(t, reef.View(func(tx *store.Tx) error {
			c, err := tx.Collection("turtles")
			require.NoError(t, err, "could not get the collection")
			require.Equal(t, 3, countVersions(t, c, ids[0]), "expected the history of the deleted object")
			require.Equal(t, 2, countVersions(t, c, ids[1]), "expected the history of the updated object")
			require.True(t, c.Has(ids[2]), "expected the destroy marker")
			return nil
		}), "could not read the database")
	})

	t.Run("OneDatabase", func(t *testing.T) {
		manifest, restored := takeBackup(t, dbs, store.BackupOptions{Database: "lagoon", RestartHistory: true})
		require.Equal(t, uint64(1), manifest.Databases[0].Version.Scalar.VID, "expected the version in the manifest to restart")
		requireRestarted(t, filepath.Join(restored, "lagoon", "lagoon.db"))
	})
}

// Requires that every record in the database file is version 1 and is the only version
// of its ID.
func requireRestarted(t *testing.T, path string) {
	t.Helper()
	db, err := bbolt.Open(path, 0600, &bbolt.Options{ReadOnly: true})
	require.NoError(t, err, "could not open the copy")
	defer db.Close()

	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		return tx.ForEach(func(name []byte, bkt *bbolt.Bucket) error {
			seen := make(map[string]bool)
			return bkt.ForEach(func(key, value []byte) error {
				if value == nil || keys.Key(key).Check() != nil {
					return nil
				}

				require.Equal(t, uint64(1), keys.Key(key).Version().VID, "expected version 1 in bucket %x of %s", name, path)
				id := string(keys.Key(key).ObjectPrefix())
				require.False(t, seen[id], "expected one version of each record in bucket %x of %s", name, path)
				seen[id] = true
				return nil
			})
		})
	}), "could not read the copy")
}

// History is removed in batches, so that one transaction does not hold all of the
// changes. This writes more than one batch of them.
func TestBackupRestartHistoryBatches(t *testing.T) {
	dbs := openDatabases(t, t.TempDir())
	require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "could not create the database")
	reef, err := dbs.Get("reef")
	require.NoError(t, err, "could not get the database")
	require.NoError(t, reef.New(&metadata.Collection{Name: "turtles"}), "could not create the collection")

	const count = 40
	document := bytes.Repeat([]byte("x"), 1<<20)
	ids := make([]ulid.ULID, 0, count)
	require.NoError(t, reef.Update(func(tx *store.Tx) error {
		c, err := tx.Collection("turtles")
		if err != nil {
			return err
		}

		for range count {
			meta := &metadata.Metadata{MIME: "application/octet-stream"}
			if err = c.Create(meta, []byte("first")); err != nil {
				return err
			}

			if err = c.Update(meta, document, nil); err != nil {
				return err
			}
			ids = append(ids, meta.ObjectID)
		}
		return nil
	}), "could not write the objects")

	_, restored := takeBackup(t, dbs, store.BackupOptions{RestartHistory: true})
	requireRestarted(t, filepath.Join(restored, "reef", "reef.db"))

	copied, err := openDatabases(t, restored).Get("reef")
	require.NoError(t, err, "could not get the copy of the database")
	require.NoError(t, copied.View(func(tx *store.Tx) error {
		c, err := tx.Collection("turtles")
		require.NoError(t, err, "expected the collection to be copied")

		for i, id := range ids {
			obj, err := c.Retrieve(id, nil)
			require.NoError(t, err, "expected object %d to be copied", i)
			data, err := obj.Data()
			require.NoError(t, err, "could not read object %d", i)
			require.Equal(t, document, data, "expected the latest document of object %d", i)
		}
		return nil
	}), "could not read the copy")
}

// Removed records are not left in the pages of the files of a backup.
func TestBackupErasesRemovedRecords(t *testing.T) {
	dbs := openDatabases(t, t.TempDir())
	require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "could not create the database")
	reef, err := dbs.Get("reef")
	require.NoError(t, err, "could not get the database")
	require.NoError(t, reef.New(&metadata.Collection{Name: "turtles"}), "could not create the collection")

	require.NoError(t, reef.Update(func(tx *store.Tx) error {
		c, err := tx.Collection("turtles")
		if err != nil {
			return err
		}

		meta := &metadata.Metadata{MIME: "text/plain"}
		if err = c.Create(meta, []byte("superseded-secret")); err != nil {
			return err
		}
		return c.Update(meta, []byte("current-document"), nil)
	}), "could not write the object")

	for _, opts := range []store.BackupOptions{{NoHistory: true}, {RestartHistory: true}} {
		_, restored := takeBackup(t, dbs, opts)
		data, err := os.ReadFile(filepath.Join(restored, "reef", "reef.db"))
		require.NoError(t, err, "could not read the copy")
		require.Contains(t, string(data), "current-document", "expected the latest version")
		require.NotContains(t, string(data), "superseded-secret", "expected the removed version to be erased")
	}
}
