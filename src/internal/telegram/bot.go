package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"kindell_send_tg_bot/src/internal/auth"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/storage"
)

const accessGranted = "Доступ активен."

type registration struct {
	users  *storage.Users
	tokens *auth.Tokens
	logger *slog.Logger
}

func newBot(cfg config.Config, logger *slog.Logger, users *storage.Users, tokens *auth.Tokens) (*bot.Bot, error) {
	if strings.TrimSpace(cfg.Telegram.Token) == "" {
		return nil, errors.New("telegram.token is required")
	}
	h := registration{users: users, tokens: tokens, logger: logger}
	return bot.New(cfg.Telegram.Token,
		bot.WithSkipGetMe(), // Checked by the Fx start hook.
		bot.WithNotAsyncHandlers(),
		bot.WithAllowedUpdates(bot.AllowedUpdates{"message"}),
		bot.WithDefaultHandler(h.handle),
		bot.WithErrorsHandler(func(error) { logger.Error("Telegram polling failed") }),
	)
}

func (h *registration) handle(ctx context.Context, client *bot.Bot, update *models.Update) {
	m := update.Message
	if m == nil || m.From == nil || m.From.ID <= 0 {
		return
	}
	args := strings.Fields(m.Text)
	if len(args) == 0 || (args[0] != "/start" && args[0] != "/auth") {
		return
	}
	text := "Откройте личный чат с ботом."
	if m.Chat.Type == models.ChatTypePrivate {
		var err error
		text, err = h.respond(ctx, m.From.ID, args)
		if err != nil {
			h.logger.Error("User registration database request failed", "error", err)
			text = "База данных недоступна. Попробуйте позже."
		}
	}
	_, err := client.SendMessage(ctx, &bot.SendMessageParams{ChatID: m.Chat.ID, Text: text})
	if err != nil && ctx.Err() == nil {
		h.logger.Error("Telegram reply failed")
	}
}

func (h *registration) respond(ctx context.Context, id int64, args []string) (string, error) {
	exists, err := h.users.Registered(ctx, id)
	if err != nil {
		return "", err
	}
	if exists {
		return accessGranted, nil
	}
	if args[0] == "/start" {
		return fmt.Sprintf("Ваш Telegram ID: %d. Передайте его администратору и отправьте полученный токен командой /auth <токен>.", id), nil
	}
	if len(args) != 2 {
		return "Введите /auth <токен>.", nil
	}
	err = h.tokens.Verify(args[1], id)
	switch {
	case errors.Is(err, auth.ErrExpired):
		return "Срок действия токена истёк. Запросите новый у администратора.", nil
	case errors.Is(err, auth.ErrWrongUser):
		return "Токен выдан для другого Telegram ID.", nil
	case err != nil:
		return "Недействительный токен.", nil
	}
	if err := h.users.Register(ctx, id); err != nil {
		return "", err
	}
	return accessGranted, nil
}
