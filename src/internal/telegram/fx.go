package telegram

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/go-telegram/bot"
	"go.uber.org/fx"
)

var Module = fx.Module("telegram",
	fx.Provide(newBot),
	fx.Invoke(registerLifecycle),
)

func registerLifecycle(lifecycle fx.Lifecycle, client *bot.Bot, h *commands, logger *slog.Logger) {
	var cancel context.CancelFunc
	done := make(chan struct{})
	lifecycle.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			if _, err := client.GetMe(ctx); err != nil {
				return telegramError("getMe", err)
			}
			pollCtx, stop := context.WithCancel(context.Background())
			cancel = stop
			go func() {
				defer close(done)
				workerDone := make(chan struct{})
				go func() {
					defer close(workerDone)
					h.documents.run(pollCtx, func(a album) { h.deliverAlbum(pollCtx, client, a) })
				}()
				client.Start(pollCtx)
				stop()
				<-workerDone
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
				return fmt.Errorf("stop Telegram polling: %w", ctx.Err())
			}
		},
	})
}
