/*
The golden command writes the golden test vectors that clients in other languages use
to check that they encode and decode values as Honu does. Run it from the root of the
repository to write the archives that the documentation site publishes:

	go run ./cmd/golden

Use -format to write the archive of only one format.
*/
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/errors"
	lani "go.rtnl.ai/honu/pkg/lani/golden"
	msgpack "go.rtnl.ai/honu/pkg/msgpack/golden"

	"github.com/urfave/cli/v2"
)

// An encoding that has golden test vectors. The archive of its vectors is written to
// the directory named for it in the output directory.
type format struct {
	name     string
	generate func(io.Writer) error
}

// Every format, in the order that their archives are written.
var formats = []format{
	{name: "lani", generate: lani.Generate},
	{name: "msgpack", generate: msgpack.Generate},
}

// The name of the archive in the directory of each format.
const archive = "golden.zip"

func main() {
	if err := newApp().Run(os.Args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newApp() *cli.App {
	app := cli.NewApp()
	app.Name = "golden"
	app.Version = pkg.Version(true)
	app.Usage = "write the golden test vectors of the encodings used by honudb"
	app.HideHelpCommand = true
	app.Action = generate
	app.Flags = []cli.Flag{
		&cli.StringFlag{
			Name:  "format",
			Usage: fmt.Sprintf("write only the archive of one format (%s)", strings.Join(formatNames(), ", ")),
		},
		&cli.StringFlag{
			Name:    "out",
			Aliases: []string{"o"},
			Usage:   "directory to write the archives to, as <format>/" + archive,
			Value:   filepath.Join("docs", "static"),
		},
	}
	return app
}

// Writes the archive of the requested format, or of every format.
func generate(c *cli.Context) (err error) {
	// An argument would stop the flags after it from being parsed.
	if c.Args().Present() {
		return errors.Fmt("%w: %q", errUnexpectedArgument, c.Args().First())
	}

	selected := formats
	if name := c.String("format"); name != "" {
		i := slices.IndexFunc(formats, func(f format) bool { return f.name == name })
		if i < 0 {
			return errors.Fmt("%w: %q is not one of %s", errUnknownFormat, name, strings.Join(formatNames(), ", "))
		}
		selected = formats[i : i+1]
	}

	for _, f := range selected {
		if err = write(c.App.Writer, f, filepath.Join(c.String("out"), f.name, archive)); err != nil {
			return errors.Fmt("could not write the %s golden vectors: %w", f.name, err)
		}
	}
	return nil
}

// Writes the archive of a format to path. It is generated in memory so that an error
// does not leave a partial zip behind.
func write(log io.Writer, f format, path string) (err error) {
	var buf bytes.Buffer
	if err = f.generate(&buf); err != nil {
		return err
	}

	// Regenerating the archive changes the modification times in its zip headers, so
	// an archive whose files are unchanged is left as it is rather than rewritten.
	if existing, err := os.ReadFile(path); err == nil {
		if same, _ := lani.SameContents(existing, buf.Bytes()); same {
			fmt.Fprintf(log, "%s is up to date\n", path)
			return nil
		}
	}

	if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	if err = os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return err
	}

	fmt.Fprintf(log, "wrote %s\n", path)
	return nil
}

func formatNames() []string {
	names := make([]string, 0, len(formats))
	for _, f := range formats {
		names = append(names, f.name)
	}
	return names
}
