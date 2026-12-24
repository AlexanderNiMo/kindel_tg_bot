package telegram

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
)

func (h *commands) setEmail(ctx context.Context, id int64, input string) (string, error) {
	email, hint := parseKindleEmail(input)
	if hint != "" {
		h.logger.WarnContext(ctx, "Kindle address rejected")
		return hint, nil
	}
	if err := h.users.SetKindleEmail(ctx, id, email); err != nil {
		return "", fmt.Errorf("save Kindle address: %w", err)
	}
	return "Kindle-адрес сохранён: " + email + "\nДобавьте " + h.sender.From() + " в список разрешённых отправителей в настройках Kindle, затем пришлите EPUB.", nil
}

func parseKindleEmail(input string) (email, hint string) {
	const domain = "kindle.com"
	const usage = "Укажите один адрес в формате /email reader@kindle.com"
	if input == "" || strings.ContainsAny(input, "\r\n") {
		return "", usage
	}
	// Parse a bare mailbox, including quoted local parts, without display names or lists.
	_, err := mail.ParseAddress("<" + input + ">")
	if err != nil {
		return "", usage
	}
	at := strings.LastIndexByte(input, '@')
	if at < 1 || at > 64 {
		return "", usage
	}
	if len(input[at+1:]) != len(domain) || !strings.EqualFold(input[at+1:], domain) {
		return "", "Используйте адрес с доменом @kindle.com"
	}
	return input[:at+1] + domain, ""
}
