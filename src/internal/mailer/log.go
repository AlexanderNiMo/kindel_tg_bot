package mailer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"regexp"

	"kindell_send_tg_bot/src/internal/diagnostic"
)

var enhancedStatus = regexp.MustCompile(`^([245]\.[0-9]{1,3}\.[0-9]{1,3})(?:\s|$)`)

func (s *Sender) failure(ctx context.Context, stage string, err error) error {
	attrs := []slog.Attr{
		slog.String("stage", stage),
		slog.String("host", s.cfg.Host),
		slog.Int("port", s.cfg.Port),
		slog.String("tls", s.cfg.TLS),
	}
	var reason string
	if reply, ok := errors.AsType[*textproto.Error](err); ok {
		// Free-form SMTP replies may echo addresses or authentication data.
		attrs = append(attrs, slog.Int("smtp_code", reply.Code))
		reason = fmt.Sprintf("SMTP %d", reply.Code)
		if match := enhancedStatus.FindStringSubmatch(reply.Msg); match != nil {
			attrs = append(attrs, slog.String("enhanced_status", match[1]))
			reason += " " + match[1]
		}
	} else {
		reason = failureReason(ctx, err)
		if stage == "write_message" {
			reason = err.Error()
		}
		attrs = append(attrs, slog.String("reason", reason))
	}
	msg := "SMTP delivery failed"
	if errors.Is(err, ErrUnconfirmed) {
		msg = "SMTP acceptance unconfirmed"
	}
	wrapped := fmt.Errorf("SMTP %s: %w", stage, diagnostic.Describe(reason, err))
	s.logger.LogAttrs(ctx, slog.LevelError, msg, append(attrs, slog.Any("error", wrapped))...)
	return wrapped
}

func failureReason(ctx context.Context, err error) string {
	if errors.Is(err, ErrMessageTooLarge) {
		return ErrMessageTooLarge.Error()
	}
	if ctx.Err() != nil {
		return ctx.Err().Error()
	}
	if reason := diagnostic.NetworkReason(err); reason != "" {
		return reason
	}
	// PlainAuth and net/smtp can fail locally before receiving an SMTP code.
	switch err.Error() {
	case "smtp: server doesn't support AUTH", "unencrypted connection", "wrong host name", "unexpected server challenge":
		return err.Error()
	}
	return fmt.Sprintf("protocol or I/O failure (%T)", err)
}
