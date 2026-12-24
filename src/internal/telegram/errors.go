package telegram

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/go-telegram/bot"

	"kindell_send_tg_bot/src/internal/diagnostic"
)

// The SDK sometimes embeds whole updates, response bodies and URLs in errors.
var apiStatus = regexp.MustCompile(`error response from telegram for method [A-Za-z]+, ([0-9]{3}) `)

func telegramError(method string, err error) error {
	return fmt.Errorf("telegram %s: %w", method, diagnostic.Describe(telegramReason(err), err))
}

func telegramReason(err error) string {
	if reason := diagnostic.NetworkReason(err); reason != "" {
		return reason
	}
	switch {
	case errors.Is(err, bot.ErrorUnauthorized):
		return "HTTP 401 unauthorized"
	case errors.Is(err, bot.ErrorForbidden):
		return "HTTP 403 forbidden"
	case errors.Is(err, bot.ErrorBadRequest):
		return "HTTP 400 bad request"
	case errors.Is(err, bot.ErrorNotFound):
		return "HTTP 404 not found"
	case errors.Is(err, bot.ErrorConflict):
		return "HTTP 409 conflict"
	}
	if rate, ok := errors.AsType[*bot.TooManyRequestsError](err); ok {
		return fmt.Sprintf("HTTP 429, retry after %d seconds", rate.RetryAfter)
	}
	if _, ok := errors.AsType[*bot.MigrateError](err); ok {
		return "HTTP 400 chat migrated"
	}
	if syntax, ok := errors.AsType[*json.SyntaxError](err); ok {
		return fmt.Sprintf("invalid JSON at byte %d", syntax.Offset)
	}
	if field, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return fmt.Sprintf("unexpected JSON type at byte %d", field.Offset)
	}
	if status := apiStatus.FindStringSubmatch(err.Error()); status != nil {
		return "HTTP " + status[1]
	}
	return fmt.Sprintf("unexpected Telegram response or transport error (%T)", err)
}
