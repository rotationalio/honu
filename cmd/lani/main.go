package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/lani/golden"

	"github.com/urfave/cli/v2"
)

func main() {
	app := cli.NewApp()
	app.Name = "lani"
	app.Version = pkg.Version(true)
	app.Usage = "tools for the lani binary encoding used by honudb"
	app.Commands = []*cli.Command{
		{
			Name:   "golden",
			Usage:  "write the lani golden test vectors to a zip archive",
			Action: generate,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:    "out",
					Aliases: []string{"o"},
					Usage:   "path of the zip archive to write",
					Value:   filepath.Join("docs", "static", "lani", "golden.zip"),
				},
			},
		},
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Generates the archive in memory so that an error does not leave a partial zip behind.
func generate(c *cli.Context) (err error) {
	var buf bytes.Buffer
	if err = golden.Generate(&buf); err != nil {
		return cli.Exit(err, 1)
	}

	// Regenerating the archive changes the modification times in its zip headers, so
	// an archive whose files are unchanged is left as it is rather than rewritten.
	out := c.String("out")
	if existing, err := os.ReadFile(out); err == nil {
		if same, _ := golden.SameContents(existing, buf.Bytes()); same {
			fmt.Printf("%s is up to date\n", out)
			return nil
		}
	}

	if err = os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return cli.Exit(err, 1)
	}

	if err = os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		return cli.Exit(err, 1)
	}
	return nil
}
