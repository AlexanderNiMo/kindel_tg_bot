package telegram

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/epub"
	"kindell_send_tg_bot/src/internal/mailer"
)

const tooLarge = "Книга превышает лимит 20 МБ (20 000 000 байт)."
const downloadFailed = "Не удалось скачать книгу из Telegram. Пришлите файл ещё раз."

var errTooLarge = errors.New("book exceeds size limit")

func (h *commands) sendDocument(ctx context.Context, client *bot.Bot, id int64, doc *models.Document) (string, error) {
	saved, err := h.users.KindleEmail(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return registrationHint(id), nil
	}
	if err != nil {
		return "", err
	}
	to, hint := parseKindleEmail(saved)
	if hint != "" {
		return "Сначала задайте Kindle-адрес командой /email reader@kindle.com.", nil
	}
	filename := path.Base(strings.ReplaceAll(doc.FileName, "\\", "/"))
	if !strings.EqualFold(path.Ext(filename), ".epub") {
		return "Пока поддерживается только формат EPUB. Пришлите файл с расширением .epub.", nil
	}
	if strings.IndexFunc(filename, unicode.IsControl) >= 0 {
		return "Переименуйте файл и пришлите EPUB ещё раз.", nil
	}
	if doc.FileSize > book.MaxSize {
		return tooLarge, nil
	}

	file, err := client.GetFile(ctx, &bot.GetFileParams{FileID: doc.FileID})
	if err != nil || file == nil || file.FilePath == "" {
		return downloadFailed, nil
	}
	if file.FileSize > book.MaxSize {
		return tooLarge, nil
	}
	tmp, err := os.CreateTemp("", "kindle-*.epub")
	if err != nil {
		return "Не удалось создать временный файл для книги.", nil
	}
	defer func() {
		if err := tmp.Close(); err != nil {
			h.logger.Error("Closing temporary book failed")
		}
		if err := os.Remove(tmp.Name()); err != nil {
			h.logger.Error("Removing temporary book failed")
		}
	}()
	size, err := download(ctx, client.FileDownloadLink(file), tmp)
	if errors.Is(err, errTooLarge) {
		return tooLarge, nil
	}
	if err != nil {
		return downloadFailed, nil
	}
	if err := epub.Validate(tmp, size); err != nil {
		return "Не удалось проверить EPUB. Проверьте файл и пришлите книгу ещё раз.", nil
	}
	err = h.sender.Send(ctx, to, filename, io.NewSectionReader(tmp, 0, size))
	switch {
	case errors.Is(err, mailer.ErrUnconfirmed):
		return "Почтовый сервис не подтвердил приём письма. Проверьте библиотеку Kindle перед повторной отправкой.", nil
	case err != nil:
		return "Не удалось отправить письмо через почтовый сервис.", nil
	default:
		return "Письмо отправлено на " + to, nil
	}
}

var downloadClient = &http.Client{
	Timeout:       2 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func download(ctx context.Context, url string, dst io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := downloadClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, errors.New("file download failed")
	}
	if resp.ContentLength > book.MaxSize {
		return 0, errTooLarge
	}
	size, err := io.Copy(dst, io.LimitReader(resp.Body, book.MaxSize+1))
	if size > book.MaxSize {
		return 0, errTooLarge
	}
	return size, err
}
