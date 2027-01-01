package store_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
)

func TestRestoreReplica(t *testing.T) {
	source := openDatabases(t, t.TempDir())
	ids := createBackupData(t, source, "reef")
	createBackupData(t, source, "lagoon")
	archive := backupBytes(t, source, store.BackupOptions{})

	oldKey, err := source.SigningKey(time.Now())
	require.NoError(t, err, "could not get the signing key")

	t.Run("IntoEmptyDirectory", func(t *testing.T) {
		// A new volume can have a directory such as lost+found.
		dir := filepath.Join(t.TempDir(), "data")
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "lost+found"), 0700), "could not create a directory")

		found, err := store.HasData(dir)
		require.NoError(t, err, "could not check the directory")
		require.False(t, found, "expected no replica")

		manifest, err := restoreBytes(dir, archive)
		require.NoError(t, err, "could not restore the backup")
		require.ElementsMatch(t, []string{"reef", "lagoon"}, databaseNames(*manifest), "expected the manifest of the backup")

		found, err = store.HasData(dir)
		require.NoError(t, err, "could not check the directory")
		require.True(t, found, "expected a replica")
		requireNoTemporary(t, dir)

		dbs := openDatabases(t, dir)
		requireBackupData(t, dbs, "reef", ids, 2)

		// The seed of the old key is not in the backup, so there is a new key.
		key, err := dbs.SigningKey(time.Now())
		require.NoError(t, err, "expected the replica to be able to sign")
		require.NotEqual(t, oldKey.ID, key.ID, "expected a new signing key")

		keys, err := dbs.System().SigningKeys()
		require.NoError(t, err, "could not list the signing keys")
		require.Len(t, keys, 2, "expected the old key to verify tokens that it signed")
	})

	t.Run("NotEmpty", func(t *testing.T) {
		dir := t.TempDir()
		dbs := openDatabases(t, dir)
		createBackupData(t, dbs, "atoll")
		require.NoError(t, dbs.Close(), "could not close the registry")

		_, err := restoreBytes(dir, archive)
		require.ErrorIs(t, err, store.ErrDataNotEmpty, "expected a replica not to be overwritten")
		require.NoDirExists(t, filepath.Join(dir, "reef"), "expected nothing to be restored")

		listed, err := openDatabases(t, dir).List()
		require.NoError(t, err, "could not list the databases")
		require.Len(t, listed, 1, "expected the replica to be unchanged")
	})

	t.Run("Unfinished", func(t *testing.T) {
		// A restore that stopped after moving two of the databases.
		dir := t.TempDir()
		for _, name := range []string{"reef", "honu"} {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, name), 0700), "could not create a directory")
			require.NoError(t, os.WriteFile(filepath.Join(dir, name, name+".db"), []byte("partial"), 0600), "could not write a file")
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".restore"), []byte(`["honu","reef","lagoon"]`), 0600), "could not write the marker")

		found, err := store.HasData(dir)
		require.NoError(t, err, "could not check the directory")
		require.False(t, found, "expected an unfinished restore not to count as a replica")

		conf := databasesConfig(dir)
		_, err = store.OpenDatabases(&conf)
		require.ErrorIs(t, err, store.ErrUnfinishedRestore, "expected the replica not to start")

		_, err = restoreBytes(dir, archive)
		require.NoError(t, err, "expected the restore to be run again")
		requireBackupData(t, openDatabases(t, dir), "reef", ids, 2)
	})

	t.Run("RestartHistory", func(t *testing.T) {
		dir := t.TempDir()
		_, err := restoreBytes(dir, backupBytes(t, source, store.BackupOptions{RestartHistory: true}))
		require.NoError(t, err, "could not restore the backup")
		requireBackupData(t, openDatabases(t, dir), "reef", ids, 1)
	})

	t.Run("ReadOnly", func(t *testing.T) {
		conf := databasesConfig(t.TempDir())
		conf.Store.ReadOnly = true
		_, err := store.Restore(context.Background(), &conf, bytes.NewReader(archive))
		require.ErrorIs(t, err, errors.ErrReadOnlyDB, "expected a read-only replica not to be restored")
	})

	t.Run("Canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		dir := t.TempDir()
		conf := databasesConfig(dir)
		_, err := store.Restore(ctx, &conf, bytes.NewReader(archive))
		require.ErrorIs(t, err, context.Canceled, "expected the restore to be canceled")
		requireNoTemporary(t, dir)
		require.NoDirExists(t, filepath.Join(dir, "honu"), "expected nothing to be restored")
	})
}

func TestRestoreDatabase(t *testing.T) {
	source := openDatabases(t, t.TempDir())
	ids := createBackupData(t, source, "reef")
	archive := backupBytes(t, source, store.BackupOptions{Database: "reef"})

	t.Run("IntoReplica", func(t *testing.T) {
		dir := t.TempDir()
		dbs := openDatabases(t, dir)
		createBackupData(t, dbs, "atoll")
		require.NoError(t, dbs.Close(), "could not close the registry")

		_, err := restoreBytes(dir, archive)
		require.NoError(t, err, "could not restore the database")
		requireNoTemporary(t, dir)

		dbs = openDatabases(t, dir)
		listed, err := dbs.List()
		require.NoError(t, err, "could not list the databases")
		require.Len(t, listed, 2, "expected the database to be added")
		requireBackupData(t, dbs, "reef", ids, 2)
		require.NoError(t, dbs.Close(), "could not close the registry")

		_, err = restoreBytes(dir, archive)
		require.ErrorIs(t, err, errors.ErrDatabaseExists, "expected the name to be in use")

		// A dropped database can be restored, as the next version after the drop.
		dbs = openDatabases(t, dir)
		require.NoError(t, dbs.Drop("reef"), "could not drop the database")
		require.NoError(t, dbs.Close(), "could not close the registry")

		_, err = restoreBytes(dir, archive)
		require.NoError(t, err, "could not restore the dropped database")

		dbs = openDatabases(t, dir)
		db, err := dbs.Retrieve("reef")
		require.NoError(t, err, "expected the database to be in the catalog")
		require.Equal(t, uint64(3), db.Version.Scalar.VID, "expected the version after the tombstone")
		requireBackupData(t, dbs, "reef", ids, 2)
	})

	t.Run("IntoEmptyDirectory", func(t *testing.T) {
		dir := t.TempDir()
		_, err := restoreBytes(dir, archive)
		require.NoError(t, err, "could not restore the database")
		requireBackupData(t, openDatabases(t, dir), "reef", ids, 2)
	})

	t.Run("InUse", func(t *testing.T) {
		dir := t.TempDir()
		openDatabases(t, dir)

		_, err := restoreBytes(dir, archive)
		require.ErrorIs(t, err, store.ErrDataInUse, "expected a running replica not to be restored into")
	})
}

// An archive that cannot be restored leaves nothing in the data directory.
func TestRestoreInvalidBackup(t *testing.T) {
	source := openDatabases(t, t.TempDir())
	createBackupData(t, source, "reef")
	archive := backupBytes(t, source, store.BackupOptions{})
	entries := readEntries(t, archive)
	require.Len(t, entries, 3, "expected the manifest and two databases")
	manifest, system, reef := entries[0], entries[1], entries[2]

	// Returns the archive with its manifest changed.
	changed := func(change func(*store.BackupManifest)) []byte {
		m := &store.BackupManifest{}
		require.NoError(t, json.Unmarshal(manifest.data, m), "could not decode the manifest")
		change(m)
		data, err := json.Marshal(m)
		require.NoError(t, err, "could not encode the manifest")
		return writeEntries(t, entry{manifest.name, data}, system, reef)
	}

	for _, tc := range []struct {
		name    string
		archive []byte
	}{
		{"NotGzip", []byte("not a backup")},
		{"Truncated", archive[:len(archive)-4]},
		{"NoManifest", writeEntries(t, system, reef)},
		{"Format", changed(func(m *store.BackupManifest) { m.Format = 99 })},
		{"PathInName", changed(func(m *store.BackupManifest) { m.Databases[0].Name = "../reef" })},
		{"SystemName", changed(func(m *store.BackupManifest) { m.Databases[0].Name = "honu" })},
		{"WrongDatabase", changed(func(m *store.BackupManifest) { m.Database = "lagoon" })},
		{"MissingDatabase", writeEntries(t, manifest, system)},
		{"ExtraEntry", writeEntries(t, manifest, system, reef, entry{"../escape", []byte("x")})},
		{"Duplicate", writeEntries(t, manifest, system, reef, reef)},
		{"NotADatabase", writeEntries(t, manifest, system, entry{reef.name, []byte("not bbolt")})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "data")
			_, err := restoreBytes(dir, tc.archive)
			require.ErrorIs(t, err, store.ErrInvalidBackup, "expected the backup to be refused")

			left, err := os.ReadDir(dir)
			require.NoError(t, err, "could not read the data directory")
			require.Empty(t, left, "expected nothing to be left behind")
			require.NoFileExists(t, filepath.Join(parent, "escape"), "expected nothing outside the directory")
		})
	}
}

// An entry of an archive.
type entry struct {
	name string
	data []byte
}

// Returns the entries of an archive.
func readEntries(t *testing.T, archive []byte) (entries []entry) {
	t.Helper()
	compressed, err := gzip.NewReader(bytes.NewReader(archive))
	require.NoError(t, err, "could not decompress the archive")

	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return entries
		}
		require.NoError(t, err, "could not read the archive")

		data, err := io.ReadAll(reader)
		require.NoError(t, err, "could not read the entry")
		entries = append(entries, entry{header.Name, data})
	}
}

// Returns an archive with the entries.
func writeEntries(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	compressed := gzip.NewWriter(&buf)
	writer := tar.NewWriter(compressed)
	for _, e := range entries {
		require.NoError(t, writer.WriteHeader(&tar.Header{Name: e.name, Size: int64(len(e.data)), Mode: 0600}), "could not write a header")
		_, err := writer.Write(e.data)
		require.NoError(t, err, "could not write an entry")
	}
	require.NoError(t, writer.Close(), "could not close the archive")
	require.NoError(t, compressed.Close(), "could not close the archive")
	return buf.Bytes()
}

// Returns the archive of a backup.
func backupBytes(t *testing.T, dbs *store.Databases, opts store.BackupOptions) []byte {
	t.Helper()
	backup, err := dbs.Backup(context.Background(), opts)
	require.NoError(t, err, "could not take the backup")
	defer backup.Close()

	var buf bytes.Buffer
	_, err = backup.WriteTo(&buf)
	require.NoError(t, err, "could not write the backup")
	return buf.Bytes()
}

// Restores the archive into the directory.
func restoreBytes(dir string, archive []byte) (*store.BackupManifest, error) {
	conf := databasesConfig(dir)
	return store.Restore(context.Background(), &conf, bytes.NewReader(archive))
}

// Requires that the restore left no temporary files in the directory.
func requireNoTemporary(t *testing.T, dir string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(dir, ".*"))
	require.NoError(t, err, "could not search the data directory")
	require.Empty(t, left, "expected no temporary files")
}

// A database that is opened with a large memory map works as any other.
func TestInitialMmapSize(t *testing.T) {
	conf := databasesConfig(t.TempDir())
	conf.Store.InitialMmapSize = 64 << 20
	dbs := openWith(t, conf)
	defer dbs.Close()
	require.NoError(t, dbs.Create(&metadata.Database{Name: "reef"}), "could not create a database")

	conf.Store.InitialMmapSize = -1
	_, err := store.OpenDatabases(&conf)
	require.ErrorContains(t, err, "initialMmapSize", "expected a negative size to be refused")
}
