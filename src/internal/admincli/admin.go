package admincli

import (
	"context"
	"errors"

	"github.com/urfave/cli/v3"
)

func Command() *cli.Command {
	return &cli.Command{
		Name:  "admin",
		Usage: "Administer registration tokens",
		Commands: []*cli.Command{
			{
				Name:  "issue-token",
				Usage: "Issue a registration token for a Telegram user",
				Flags: []cli.Flag{
					&cli.Int64Flag{Name: "telegram-id", Required: true, Usage: "recipient Telegram user ID"},
					&cli.DurationFlag{Name: "ttl", Required: true, Usage: "token validity duration, e.g. 30m"},
				},
				Action: func(_ context.Context, cmd *cli.Command) error {
					if cmd.Args().Present() {
						return errors.New("unexpected issue-token arguments")
					}
					return issueToken(cmd.String("config"), cmd.Int64("telegram-id"), cmd.Duration("ttl"), cmd.Writer)
				},
			},
		},
	}
}
