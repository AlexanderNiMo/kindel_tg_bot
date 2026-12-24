package telegram

import (
	"context"
	"log/slog"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"kindell_send_tg_bot/src/internal/config"
)

func newBot(cfg config.Config, logger *slog.Logger) (*bot.Bot, error) {
	return bot.New(cfg.Telegram.Token,
		bot.WithSkipGetMe(), // The Fx start hook performs the check with its startup context.
		bot.WithNotAsyncHandlers(),
		bot.WithAllowedUpdates(bot.AllowedUpdates{"message"}),
		bot.WithDefaultHandler(func(context.Context, *bot.Bot, *models.Update) {}),
		bot.WithErrorsHandler(func(error) {
			// Telegram request errors may contain the bot token in the URL.
			logger.Error("Telegram polling failed")
		}),
		bot.WithMessageTextHandler("/start", bot.MatchTypeExact,
			func(ctx context.Context, client *bot.Bot, update *models.Update) {
				_, err := client.SendMessage(ctx, &bot.SendMessageParams{
					ChatID: update.Message.Chat.ID,
					Text:   "Бот на связи.",
				})
				if err != nil && ctx.Err() == nil {
					logger.Error("Telegram /start reply failed")
				}
			}),
	)
}
