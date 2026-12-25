package telegram

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/conversion"
	"kindell_send_tg_bot/src/internal/diagnostic"
	"kindell_send_tg_bot/src/internal/epub"
	"kindell_send_tg_bot/src/internal/mailer"
)

const tooLarge = "Книга превышает лимит 20 МБ (20 000 000 байт)."
const downloadFailed = "Не удалось скачать книгу из Telegram. Пришлите файл ещё раз."

type bookSource struct {
	filename, source, failure string
	fetch                     func(context.Context, io.Writer) (int64, error)
}

func (h *commands) sendDocuments(ctx context.Context, client *bot.Bot, id int64, docs []*models.Document) (string, error) {
	to, hint, err := h.kindleAddress(ctx, id)
	if hint != "" || err != nil {
		return hint, err
	}
	books := make([]bookSource, 0, len(docs))
	for i, doc := range docs {
		b, hint := h.telegramBook(ctx, client, doc)
		if hint != "" {
			return bookHint(i, len(docs), hint), nil
		}
		books = append(books, b)
	}
	return h.deliverBooks(ctx, to, books)
}

func bookHint(index, count int, hint string) string {
	if count == 1 {
		return hint
	}
	return fmt.Sprintf("Книга %d из %d. %s Письмо с альбомом не отправлено.", index+1, count, hint)
}

func (h *commands) telegramBook(ctx context.Context, client *bot.Bot, doc *models.Document) (bookSource, string) {
	filename := path.Base(strings.ReplaceAll(doc.FileName, "\\", "/"))
	ext := strings.ToLower(path.Ext(filename))
	if ext != ".epub" && ext != ".fb2" {
		h.logger.WarnContext(ctx, "Unsupported document extension")
		return bookSource{}, "Пришлите книгу в формате FB2 или EPUB."
	}
	if strings.IndexFunc(filename, unicode.IsControl) >= 0 {
		h.logger.WarnContext(ctx, "Document name contains control characters")
		return bookSource{}, "Переименуйте файл и пришлите книгу ещё раз."
	}
	if doc.FileSize > book.MaxSize {
		h.logger.WarnContext(ctx, "Document exceeds size limit", "size_bytes", doc.FileSize, "limit_bytes", book.MaxSize)
		return bookSource{}, tooLarge
	}

	return bookSource{filename, "telegram", downloadFailed, func(ctx context.Context, dst io.Writer) (int64, error) {
		file, err := client.GetFile(ctx, &bot.GetFileParams{FileID: doc.FileID})
		if err != nil {
			return 0, telegramError("getFile", err)
		}
		if file == nil || file.FilePath == "" {
			return 0, errors.New("telegram getFile returned no file path")
		}
		if file.FileSize > book.MaxSize {
			return 0, fmt.Errorf("%w: Telegram reports %d bytes", book.ErrTooLarge, file.FileSize)
		}
		return download(ctx, h.downloads, client.FileDownloadLink(file), dst)
	}}, ""
}

func (h *commands) kindleAddress(ctx context.Context, id int64) (string, string, error) {
	saved, err := h.users.KindleEmail(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", registrationHint(id), nil
	}
	if err != nil {
		return "", "", fmt.Errorf("read Kindle address: %w", err)
	}
	to, hint := parseKindleEmail(saved)
	if hint != "" {
		return "", "Сначала задайте Kindle-адрес командой /email reader@kindle.com.", nil
	}
	return to, "", nil
}

func (h *commands) deliverBooks(ctx context.Context, to string, books []bookSource) (string, error) {
	dir, err := os.MkdirTemp("", "kindle-book-*")
	if err != nil {
		return "Не удалось создать временный каталог для книги.", fmt.Errorf("create book directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			h.logger.Error("Removing temporary book directory failed", "error", err)
		}
	}()
	attachments := make([]mailer.Attachment, 0, len(books))
	names := make(map[string]bool)
	for i, b := range books {
		base := filepath.Join(dir, fmt.Sprintf("book-%d", i))
		f, name, hint, err := h.prepareBook(ctx, base, b)
		if err != nil || hint != "" {
			return bookHint(i, len(books), hint), err
		}
		defer func() {
			if err := f.Close(); err != nil {
				h.logger.ErrorContext(ctx, "Close EPUB attachment failed", "error", err)
			}
		}()
		original := name
		for n := 2; names[strings.ToLower(name)]; n++ {
			ext := path.Ext(original)
			name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(original, ext), n, ext)
		}
		names[strings.ToLower(name)] = true
		attachments = append(attachments, mailer.Attachment{Name: name, Body: f})
	}
	err = h.sender.Send(ctx, to, attachments)
	switch {
	case errors.Is(err, mailer.ErrMessageTooLarge):
		return "Письмо превышает допустимый размер. Разделите книги на несколько альбомов.", nil
	case errors.Is(err, mailer.ErrUnconfirmed):
		return "Почтовый сервис не подтвердил приём письма. Проверьте библиотеку Kindle перед повторной отправкой.", nil
	case err != nil:
		return "Не удалось отправить письмо через почтовый сервис.", nil
	default:
		if len(books) > 1 {
			return fmt.Sprintf("Письмо отправлено на %s. Книг во вложении: %d.", to, len(books)), nil
		}
		return "Письмо отправлено на " + to, nil
	}
}

func (h *commands) prepareBook(ctx context.Context, base string, b bookSource) (*os.File, string, string, error) {
	filename := b.filename
	ext := strings.ToLower(path.Ext(filename))
	input := base + ext
	tmp, err := os.Create(input)
	if err != nil {
		return nil, "", "Не удалось создать временный файл для книги.", fmt.Errorf("create temporary book: %w", err)
	}
	size, err := book.Fetch(ctx, tmp, h.downloadPolicy, h.logger.With("source", b.source), b.fetch)
	diagnostic.Close(tmp, "close downloaded book", &err)
	if errors.Is(err, book.ErrTooLarge) {
		h.logger.WarnContext(ctx, "Downloaded book exceeds size limit", "error", err)
		return nil, "", tooLarge, nil
	}
	if err != nil {
		return nil, "", b.failure, fmt.Errorf("download book: %w", err)
	}

	attachment := input
	if ext == ".fb2" {
		attachment = base + ".epub"
		err := h.converter.Convert(ctx, input, attachment)
		if errors.Is(err, conversion.ErrInvalidFB2) {
			h.logger.WarnContext(ctx, "FB2 validation failed", "error", err)
			return nil, "", "Не удалось проверить FB2. Проверьте файл и пришлите книгу ещё раз.", nil
		}
		if err != nil {
			return nil, "", "Не удалось преобразовать FB2 в EPUB.", fmt.Errorf("convert FB2 to EPUB: %w", err)
		}
		filename = strings.TrimSuffix(filename, path.Ext(filename)) + ".epub"
	}
	f, err := os.Open(attachment)
	if err != nil {
		return nil, "", "Не удалось прочитать книгу для отправки.", fmt.Errorf("open EPUB attachment: %w", err)
	}
	if ext == ".epub" {
		if err := epub.Validate(f, size); err != nil {
			diagnostic.Close(f, "close invalid EPUB", &err)
			h.logger.WarnContext(ctx, "EPUB validation failed", "size_bytes", size, "error", err)
			return nil, "", "Не удалось проверить EPUB. Проверьте файл и пришлите книгу ещё раз.", nil
		}
	}
	return f, filename, "", nil
}

func download(ctx context.Context, client *http.Client, url string, dst io.Writer) (size int64, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, telegramError("create download request", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, telegramError("download request", err)
	}
	defer diagnostic.Close(resp.Body, "close download response", &err)
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("file download returned %w", book.HTTPError(resp))
	}
	return book.CopyLimited(dst, resp.Body, resp.ContentLength)
}
