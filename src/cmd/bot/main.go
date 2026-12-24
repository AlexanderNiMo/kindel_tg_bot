package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"
	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/admincli"
)

func main() {
	if err := newCommand().Run(context.Background(), os.Args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newCommand() *cli.Command {
	return &cli.Command{
		Name:           "bot",
		Usage:          "Run and administer the Kindle Telegram bot",
		DefaultCommand: "run",
		// Keep stdout usable in scripts that capture the issued token.
		OnUsageError: func(_ context.Context, _ *cli.Command, err error, _ bool) error {
			return err
		},
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "config", Value: "config.yaml", Usage: "path to YAML configuration"},
		},
		Commands: []*cli.Command{
			{
				Name:  "run",
				Usage: "Start the Telegram bot",
				Action: func(_ context.Context, cmd *cli.Command) error {
					if cmd.Args().Present() {
						return errors.New("unexpected run arguments")
					}
					fx.New(appOptions(cmd.String("config"))).Run()
					return nil
				},
			},
			admincli.Command(),
		},
	}
}
