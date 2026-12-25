package mailer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"time"

	"github.com/emersion/go-message/mail"

	"kindell_send_tg_bot/src/internal/diagnostic"
	"kindell_send_tg_bot/src/internal/epub"
)

type Attachment struct {
	Name string
	Body io.Reader
}

var ErrMessageTooLarge = errors.New("encoded message exceeds size limit")

type limitedMessageWriter struct {
	out       io.Writer
	remaining int64
}

func (w *limitedMessageWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, ErrMessageTooLarge
	}
	n, err := w.out.Write(p)
	w.remaining -= int64(n)
	return n, err
}

func writeMessage(ctx context.Context, out io.Writer, from, to string, books []Attachment) error {
	wrap := func(op string, err error) error {
		return fmt.Errorf("%s: %w", op, diagnostic.Describe(failureReason(ctx, err), err))
	}
	var header mail.Header
	header.SetDate(time.Now())
	header.Set("From", from)
	header.Set("To", to)
	if len(books) == 0 {
		return errors.New("no book attachments")
	}
	if len(books) == 1 {
		header.SetSubject(books[0].Name)
	} else {
		header.SetSubject(fmt.Sprintf("Книги для Kindle (%d)", len(books)))
	}
	if err := header.GenerateMessageID(); err != nil {
		return wrap("generate MIME message ID", err)
	}
	message, err := mail.CreateWriter(out, header)
	if err != nil {
		return wrap("create MIME message", err)
	}
	for _, book := range books {
		var attachment mail.AttachmentHeader
		attachment.SetContentType(epub.MediaType, nil)
		attachment.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": book.Name}))
		body, err := message.CreateAttachment(attachment)
		if err != nil {
			return wrap("create EPUB attachment", err)
		}
		if _, err = io.Copy(body, book.Body); err != nil {
			return wrap("stream EPUB attachment", err)
		}
		if err := body.Close(); err != nil {
			return wrap("finish EPUB attachment", err)
		}
	}
	if err := message.Close(); err != nil {
		return wrap("finish MIME message", err)
	}
	return nil
}
