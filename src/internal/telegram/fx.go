package telegram

import (
	"context"
	"errors"
	"log/slog"

	"github.com/go-telegram/bot"
	"go.uber.org/fx"
)

var Module = fx.Module("telegram",
	fx.Provide(newBot),
	fx.Invoke(registerLifecycle),
)

func registerLifecycle(lifecycle fx.Lifecycle, client *bot.Bot, logger *slog.Logger) {
	var cancel context.CancelFunc
	done := make(chan struct{})
	lifecycle.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			if _, err := client.GetMe(ctx); err != nil {
				return errors.New("telegram getMe failed: check telegram.token, telegram.proxy and network connectivity")
			}
			pollCtx, stop := context.WithCancel(context.Background())
			cancel = stop
			go func() {
				defer close(done)
				client.Start(pollCtx)
			}()
			logger.Info("Telegram polling started")
			return nil
		},
		OnStop: func(ctx context.Context) error {
			cancel()
			select {
			case <-done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
}
