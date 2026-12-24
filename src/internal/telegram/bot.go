package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"kindell_send_tg_bot/src/internal/auth"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/conversion"
	"kindell_send_tg_bot/src/internal/mailer"
	"kindell_send_tg_bot/src/internal/storage"
)

const accessGranted = "Доступ активен. Чтобы задать или изменить Kindle-адрес, отправьте /email reader@kindle.com."

type commands struct {
	downloads *http.Client
	converter *conversion.Client
	sender    *mailer.Sender
	users     *storage.Users
	tokens    *auth.Tokens
	logger    *slog.Logger
}

func newBot(cfg config.Config, logger *slog.Logger, users *storage.Users, tokens *auth.Tokens, sender *mailer.Sender, converter *conversion.Client) (*bot.Bot, error) {
	if strings.TrimSpace(cfg.Telegram.Token) == "" {
		return nil, errors.New("telegram.token is required")
	}
	transport, err := telegramTransport(cfg.Telegram.Proxy)
	if err != nil {
		return nil, err
	}
	downloads := &http.Client{
		Transport:     transport,
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	logger = logger.With("component", "telegram")
	h := commands{downloads: downloads, users: users, tokens: tokens, logger: logger, sender: sender, converter: converter}
	return bot.New(cfg.Telegram.Token,
		bot.WithHTTPClient(time.Minute, &http.Client{Transport: transport, Timeout: time.Minute}),
		bot.WithSkipGetMe(), // Checked by the Fx start hook.
		bot.WithNotAsyncHandlers(),
		bot.WithAllowedUpdates(bot.AllowedUpdates{"message"}),
		bot.WithDefaultHandler(h.handle),
		bot.WithErrorsHandler(func(err error) { logger.Error("Telegram polling failed", "error", telegramError("polling", err)) }),
	)
}

func (h *commands) handle(ctx context.Context, client *bot.Bot, update *models.Update) {
	m := update.Message
	if m == nil || m.From == nil || m.From.ID <= 0 {
		return
	}
	command := strings.TrimSpace(m.Text)
	argument := ""
	if i := strings.IndexFunc(command, unicode.IsSpace); i >= 0 {
		argument = strings.TrimSpace(command[i:])
		command = command[:i]
	}
	if m.Document == nil && command != "/start" && command != "/auth" && command != "/email" {
		return
	}
	text := "Откройте личный чат с ботом."
	if m.Chat.Type == models.ChatTypePrivate {
		var err error
		if m.Document != nil {
			text, err = h.sendDocument(ctx, client, m.From.ID, m.Document)
		} else {
			text, err = h.respond(ctx, m.From.ID, command, argument)
		}
		if err != nil {
			h.logger.ErrorContext(ctx, "Handling Telegram update failed", "update_id", update.ID, "error", err)
			if text == "" {
				text = "База данных недоступна. Попробуйте позже."
			}
		}
	}
	_, err := client.SendMessage(ctx, &bot.SendMessageParams{ChatID: m.Chat.ID, Text: text})
	if err != nil {
		h.logger.ErrorContext(ctx, "Telegram reply failed", "update_id", update.ID, "error", telegramError("sendMessage", err))
	}
}

func (h *commands) respond(ctx context.Context, id int64, command, argument string) (string, error) {
	exists, err := h.users.Registered(ctx, id)
	if err != nil {
		return "", fmt.Errorf("check registration: %w", err)
	}
	if exists {
		if command == "/email" {
			return h.setEmail(ctx, id, argument)
		}
		return accessGranted, nil
	}
	if command != "/auth" {
		return registrationHint(id), nil
	}
	if len(strings.Fields(argument)) != 1 {
		h.logger.WarnContext(ctx, "Invalid registration command arguments")
		return "Введите /auth <токен>.", nil
	}
	err = h.tokens.Verify(argument, id)
	if err != nil {
		h.logger.WarnContext(ctx, "Registration token rejected", "error", err)
	}
	switch {
	case errors.Is(err, auth.ErrExpired):
		return "Срок действия токена истёк. Запросите новый у администратора.", nil
	case errors.Is(err, auth.ErrWrongUser):
		return "Токен выдан для другого Telegram ID.", nil
	case err != nil:
		return "Недействительный токен.", nil
	}
	if err := h.users.Register(ctx, id); err != nil {
		return "", fmt.Errorf("register user: %w", err)
	}
	return accessGranted, nil
}

func registrationHint(id int64) string {
	return fmt.Sprintf("Ваш Telegram ID: %d. Передайте его администратору и отправьте полученный токен командой /auth <токен>.", id)
}
