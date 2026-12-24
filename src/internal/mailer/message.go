package mailer

import (
	"context"
	"fmt"
	"io"
	"mime"
	"time"

	"github.com/emersion/go-message/mail"

	"kindell_send_tg_bot/src/internal/diagnostic"
	"kindell_send_tg_bot/src/internal/epub"
)

func writeMessage(ctx context.Context, out io.Writer, from, to, filename string, book io.Reader) error {
	wrap := func(op string, err error) error {
		return fmt.Errorf("%s: %w", op, diagnostic.Describe(failureReason(ctx, err), err))
	}
	var header mail.Header
	header.SetDate(time.Now())
	header.Set("From", from)
	header.Set("To", to)
	header.SetSubject(filename)
	if err := header.GenerateMessageID(); err != nil {
		return wrap("generate MIME message ID", err)
	}
	message, err := mail.CreateWriter(out, header)
	if err != nil {
		return wrap("create MIME message", err)
	}
	var attachment mail.AttachmentHeader
	attachment.SetContentType(epub.MediaType, nil)
	attachment.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	body, err := message.CreateAttachment(attachment)
	if err != nil {
		return wrap("create EPUB attachment", err)
	}
	if _, err = io.Copy(body, book); err != nil {
		return wrap("stream EPUB attachment", err)
	}
	if err := body.Close(); err != nil {
		return wrap("finish EPUB attachment", err)
	}
	if err := message.Close(); err != nil {
		return wrap("finish MIME message", err)
	}
	return nil
}
