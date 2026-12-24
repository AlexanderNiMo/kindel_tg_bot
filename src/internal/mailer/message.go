package mailer

import (
	"io"
	"mime"
	"time"

	"github.com/emersion/go-message/mail"

	"kindell_send_tg_bot/src/internal/epub"
)

func writeMessage(out io.Writer, from, to, filename string, book io.Reader) error {
	var header mail.Header
	header.SetDate(time.Now())
	header.Set("From", from)
	header.Set("To", to)
	header.SetSubject(filename)
	if err := header.GenerateMessageID(); err != nil {
		return err
	}
	message, err := mail.CreateWriter(out, header)
	if err != nil {
		return err
	}
	var attachment mail.AttachmentHeader
	attachment.SetContentType(epub.MediaType, nil)
	attachment.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	body, err := message.CreateAttachment(attachment)
	if err != nil {
		return err
	}
	if _, err = io.Copy(body, book); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	return message.Close()
}
