package main

import (
	"os"
	"text/tabwriter"

	"go.rtnl.ai/honu/pkg"
	"go.rtnl.ai/honu/pkg/config"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/server"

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
