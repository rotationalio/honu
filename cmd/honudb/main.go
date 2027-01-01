package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/utils"

	"github.com/joho/godotenv"
	"github.com/urfave/cli/v2"
	confire "go.rtnl.ai/confire/usage"
)

func main() {
	// cSpell:ignore dotenv godotenv
	// If a dotenv file exists load it for configuration
	godotenv.Load()

	// Create HonuDB command line application
	app := cli.NewApp()
	app.Name = "honudb"
	app.Version = pkg.Version(true)
	app.Usage = "run and manage a honudb replica service"
	app.Flags = []cli.Flag{}
	app.Commands = []*cli.Command{
		{
			Name:     "serve",
			Usage:    "run the honu replica service",
			Category: "server",
			Action:   serve,
			Flags:    []cli.Flag{},
		},
		{
			Name:     "config",
			Usage:    "print honu database replica configuration guide",
			Category: "server",
			Action:   usage,
			Flags: []cli.Flag{
				&cli.BoolFlag{
					Name:    "list",
					Aliases: []string{"l"},
					Usage:   "print in list mode instead of table mode",
				},
			},
		},
		{
			Name:      "restore",
			Usage:     "restore a backup into the data directory of a stopped replica",
			ArgsUsage: "source",
			Description: "The source is a backup archive: the path of a file, an http or https URL, or - for\n" +
				"standard input. The replica is configured by the same environment as serve.",
			Category: "server",
			Action:   restore,
			Flags: []cli.Flag{
				&cli.BoolFlag{
					Name:  "if-empty",
					Usage: "do nothing if the data directory already holds a replica, without reading the source",
				},
				&cli.DurationFlag{
					Name:  "timeout",
					Usage: "the longest that the restore can take",
					Value: 10 * time.Minute,
				},
			},
		},
	}

	if err := app.Run(os.Args); err != nil {
		logger.Fatal("could not run honudb", logger.Err(err))
	}
}

//===========================================================================
// Server Commands
//===========================================================================

func serve(c *cli.Context) (err error) {
	var honu *server.Server
	if honu, err = server.New(nil); err != nil {
		return cli.Exit(err, 1)
	}

	if err = honu.Serve(); err != nil {
		return cli.Exit(err, 1)
	}
	return nil
}

func usage(c *cli.Context) error {
	tabs := tabwriter.NewWriter(os.Stdout, 1, 0, 4, ' ', 0)
	format := confire.DefaultTableFormat
	if c.Bool("list") {
		format = confire.DefaultListFormat
	}

	var conf config.Config
	if err := confire.Usagef(config.Prefix, &conf, tabs, format); err != nil {
		return cli.Exit(err, 1)
	}

	tabs.Flush()
	return nil
}

func restore(c *cli.Context) (err error) {
	if c.NArg() != 1 {
		return cli.Exit("restore needs one source: a file, a URL, or -", 1)
	}

	var conf *config.Config
	if conf, err = config.New(); err != nil {
		return cli.Exit(err, 1)
	}

	// The source is not opened if there is nothing to do, so that an init container
	// still succeeds when the URL that it was given has expired.
	if c.Bool("if-empty") {
		var found bool
		if found, err = store.HasData(conf.Store.DataDir); err != nil {
			return cli.Exit(err, 1)
		}

		if found {
			fmt.Println("the data directory already holds a replica: nothing was restored")
			return nil
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, cancel := context.WithTimeout(ctx, c.Duration("timeout"))
	defer cancel()

	var source io.ReadCloser
	if source, err = utils.OpenSource(ctx, c.Args().First(), os.Stdin); err != nil {
		return cli.Exit(err, 1)
	}
	defer source.Close()

	var manifest *store.BackupManifest
	if manifest, err = store.Restore(ctx, conf, source); err != nil {
		return cli.Exit(err, 1)
	}

	fmt.Printf("restored %d databases from the backup of %s\n", len(manifest.Databases), manifest.Created.Format(time.RFC3339))
	return nil
}
