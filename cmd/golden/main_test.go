package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Runs the command with the arguments and returns what it printed.
func run(args ...string) (string, error) {
	var out strings.Builder
	app := newApp()
	app.Writer = &out
	app.ErrWriter = io.Discard
	err := app.Run(append([]string{"golden"}, args...))
	return out.String(), err
}

func TestGenerate(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		written []string
		skipped []string
	}{
		{"all formats", nil, []string{"lani", "msgpack"}, nil},
		{"lani", []string{"-format", "lani"}, []string{"lani"}, []string{"msgpack"}},
		{"msgpack", []string{"-format", "msgpack"}, []string{"msgpack"}, []string{"lani"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			args := append([]string{"-o", dir}, tc.args...)

			out, err := run(args...)
			require.NoError(t, err, "the archives must be written")
			for _, name := range tc.skipped {
				require.NoDirExists(t, filepath.Join(dir, name), "only the requested format must be written")
			}

			// An archive with the same contents is not rewritten.
			modified := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
			for _, name := range tc.written {
				path := filepath.Join(dir, name, archive)
				require.Contains(t, out, "wrote "+path, "the command must say what it wrote")
				require.FileExists(t, path, "the archive must be in the directory of its format")
				require.NoError(t, os.Chtimes(path, modified, modified), "the modification time must be set")
			}

			out, err = run(args...)
			require.NoError(t, err, "the archives must be checked")
			for _, name := range tc.written {
				path := filepath.Join(dir, name, archive)
				require.Contains(t, out, path+" is up to date", "the command must say that nothing changed")

				info, err := os.Stat(path)
				require.NoError(t, err, "the archive must still exist")
				require.True(t, info.ModTime().Equal(modified), "an unchanged archive must be left as it is")
			}
		})
	}
}

func TestGenerateErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		err  error
	}{
		{"unknown format", []string{"-format", "protobuf"}, errUnknownFormat},
		{"argument", []string{"golden"}, errUnexpectedArgument},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := run(append([]string{"-o", dir}, tc.args...)...)
			require.ErrorIs(t, err, tc.err, "invalid arguments must be rejected")

			files, err := os.ReadDir(dir)
			require.NoError(t, err, "the output directory must be readable")
			require.Empty(t, files, "nothing must be written for invalid arguments")
		})
	}
}
