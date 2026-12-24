package admincli

import (
	"fmt"
	"io"
	"time"

	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/auth"
	"kindell_send_tg_bot/src/internal/config"
)

func issueToken(configPath string, id int64, ttl time.Duration, out io.Writer) error {
	command := fx.Module("admin", fx.Invoke(func(tokens *auth.Tokens) error {
		token, err := tokens.Issue(id, ttl)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, token)
		return err
	}))
	return fx.New(fx.NopLogger, config.Module(config.Load(configPath)), auth.Module, command).Err()
}
