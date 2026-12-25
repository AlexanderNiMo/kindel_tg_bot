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
	"kindell_send_tg_bot/src/internal/httpproxy"
	"kindell_send_tg_bot/src/internal/mailer"
	"kindell_send_tg_bot/src/internal/opds"
	"kindell_send_tg_bot/src/internal/storage"
)

const accessGranted = "Доступ активен. Чтобы задать или изменить Kindle-адрес, отправьте /email reader@kindle.com. Несколько книг можно отправить одним альбомом."

type commands struct {
	documents      documentQueue
	catalogs       *opds.Client
	picks          selections
	downloads      *http.Client
	downloadPolicy config.Download
	converter      *conversion.Client
	sender         *mailer.Sender
	users          *storage.Users
	tokens         *auth.Tokens
	logger         *slog.Logger
}

func newBot(cfg config.Config, logger *slog.Logger, users *storage.Users, tokens *auth.Tokens, sender *mailer.Sender, converter *conversion.Client, catalogs *opds.Client) (*bot.Bot, *commands, error) {
	if strings.TrimSpace(cfg.Telegram.Token) == "" {
		return nil, nil, errors.New("telegram.token is required")
	}
	transport, err := httpproxy.NewTransport(cfg.Telegram.Proxy)
	if err != nil {
		return nil, nil, fmt.Errorf("telegram: %w", err)
	}
	downloads := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	logger = logger.With("component", "telegram")
	h := &commands{
		documents: documentQueue{quiet: cfg.Telegram.AlbumWait, incoming: make(chan documentUpdate)},
		picks:     selections{users: make(map[int64]searchResults)},
		catalogs:  catalogs, downloads: downloads, downloadPolicy: cfg.Download,
		users: users, tokens: tokens, logger: logger, sender: sender, converter: converter,
	}
	client, err := bot.New(cfg.Telegram.Token,
		bot.WithHTTPClient(time.Minute, &http.Client{Transport: transport, Timeout: time.Minute}),
		bot.WithSkipGetMe(), // Checked by the Fx start hook.
		bot.WithNotAsyncHandlers(),
		bot.WithAllowedUpdates(bot.AllowedUpdates{"message", "callback_query"}),
		bot.WithDefaultHandler(h.handle),
		bot.WithErrorsHandler(func(err error) { logger.Error("Telegram polling failed", "error", telegramError("polling", err)) }),
	)
	return client, h, err
}

func (h *commands) handle(ctx context.Context, client *bot.Bot, update *models.Update) {
	if q := update.CallbackQuery; q != nil {
		h.handleSelection(ctx, client, q)
		return
	}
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
	if m.Document == nil && command != "/start" && command != "/auth" && command != "/email" && command != "/libraries" && command != "/search" && command != "/author" {
		return
	}
	var keyboard *models.InlineKeyboardMarkup
	text := "Откройте личный чат с ботом."
	if m.Chat.Type == models.ChatTypePrivate {
		var err error
		if m.Document != nil {
			text = h.documents.submit(ctx, m)
			if text == "" {
				return
			}
		} else if command == "/libraries" || command == "/search" || command == "/author" {
			text, keyboard, err = h.libraryCommand(ctx, m.From.ID, command, argument)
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
	params := &bot.SendMessageParams{ChatID: m.Chat.ID, Text: text}
	if keyboard != nil {
		params.ReplyMarkup = keyboard
	}
	_, err := client.SendMessage(ctx, params)
	if err != nil {
		h.logger.ErrorContext(ctx, "Telegram reply failed", "update_id", update.ID, "error", telegramError("sendMessage", err))
	}
}

func (h *commands) deliverAlbum(ctx context.Context, client *bot.Bot, a album) {
	text, err := h.sendDocuments(ctx, client, a.key.user, a.documents())
	if err != nil {
		h.logger.ErrorContext(ctx, "Handling Telegram update failed", "document_count", len(a.docs), "error", err)
		if text == "" {
			text = "База данных недоступна. Попробуйте позже."
		}
	}
	if ctx.Err() != nil {
		return
	}
	if _, err := client.SendMessage(ctx, &bot.SendMessageParams{ChatID: a.key.chat, Text: text}); err != nil {
		h.logger.ErrorContext(ctx, "Telegram reply failed", "error", telegramError("sendMessage", err))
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
		return h.help(), nil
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
	return h.help(), nil
}

func registrationHint(id int64) string {
	return fmt.Sprintf("Ваш Telegram ID: %d. Передайте его администратору и отправьте полученный токен командой /auth <токен>.", id)
}
