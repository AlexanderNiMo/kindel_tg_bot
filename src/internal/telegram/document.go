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

func (h *commands) sendDocument(ctx context.Context, client *bot.Bot, id int64, doc *models.Document) (string, error) {
	to, hint, err := h.kindleAddress(ctx, id)
	if err != nil || hint != "" {
		return hint, err
	}
	filename := path.Base(strings.ReplaceAll(doc.FileName, "\\", "/"))
	ext := strings.ToLower(path.Ext(filename))
	if ext != ".epub" && ext != ".fb2" {
		h.logger.WarnContext(ctx, "Unsupported document extension")
		return "Пришлите книгу в формате FB2 или EPUB.", nil
	}
	if strings.IndexFunc(filename, unicode.IsControl) >= 0 {
		h.logger.WarnContext(ctx, "Document name contains control characters")
		return "Переименуйте файл и пришлите книгу ещё раз.", nil
	}
	if doc.FileSize > book.MaxSize {
		h.logger.WarnContext(ctx, "Document exceeds size limit", "size_bytes", doc.FileSize, "limit_bytes", book.MaxSize)
		return tooLarge, nil
	}

	file, err := client.GetFile(ctx, &bot.GetFileParams{FileID: doc.FileID})
	if err != nil {
		return downloadFailed, telegramError("getFile", err)
	}
	if file == nil || file.FilePath == "" {
		return downloadFailed, errors.New("telegram getFile returned no file path")
	}
	if file.FileSize > book.MaxSize {
		h.logger.WarnContext(ctx, "Telegram file exceeds size limit", "size_bytes", file.FileSize, "limit_bytes", book.MaxSize)
		return tooLarge, nil
	}
	return h.deliverBook(ctx, to, filename, "telegram", downloadFailed, func(ctx context.Context, dst io.Writer) (int64, error) {
		return download(ctx, h.downloads, client.FileDownloadLink(file), dst)
	})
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

func (h *commands) deliverBook(ctx context.Context, to, filename, source, fetchFailure string, fetch func(context.Context, io.Writer) (int64, error)) (string, error) {
	ext := strings.ToLower(path.Ext(filename))
	dir, err := os.MkdirTemp("", "kindle-book-*")
	if err != nil {
		return "Не удалось создать временный каталог для книги.", fmt.Errorf("create book directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			h.logger.Error("Removing temporary book directory failed", "error", err)
		}
	}()
	input := filepath.Join(dir, "book"+ext)
	tmp, err := os.Create(input)
	if err != nil {
		return "Не удалось создать временный файл для книги.", fmt.Errorf("create temporary book: %w", err)
	}
	size, err := book.Fetch(ctx, tmp, h.downloadPolicy, h.logger.With("source", source), fetch)
	diagnostic.Close(tmp, "close downloaded book", &err)
	if errors.Is(err, book.ErrTooLarge) {
		h.logger.WarnContext(ctx, "Downloaded book exceeds size limit", "error", err)
		return tooLarge, nil
	}
	if err != nil {
		return fetchFailure, fmt.Errorf("download book: %w", err)
	}

	attachment := input
	if ext == ".fb2" {
		attachment = filepath.Join(dir, "book.epub")
		err := h.converter.Convert(ctx, input, attachment)
		if errors.Is(err, conversion.ErrInvalidFB2) {
			h.logger.WarnContext(ctx, "FB2 validation failed", "error", err)
			return "Не удалось проверить FB2. Проверьте файл и пришлите книгу ещё раз.", nil
		}
		if err != nil {
			return "Не удалось преобразовать FB2 в EPUB.", fmt.Errorf("convert FB2 to EPUB: %w", err)
		}
		filename = strings.TrimSuffix(filename, path.Ext(filename)) + ".epub"
	}
	f, err := os.Open(attachment)
	if err != nil {
		return "Не удалось прочитать книгу для отправки.", fmt.Errorf("open EPUB attachment: %w", err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			h.logger.ErrorContext(ctx, "Close EPUB attachment failed", "error", err)
		}
	}()
	if ext == ".epub" {
		if err := epub.Validate(f, size); err != nil {
			h.logger.WarnContext(ctx, "EPUB validation failed", "size_bytes", size, "error", err)
			return "Не удалось проверить EPUB. Проверьте файл и пришлите книгу ещё раз.", nil
		}
	}
	err = h.sender.Send(ctx, to, filename, f)
	switch {
	case errors.Is(err, mailer.ErrUnconfirmed):
		return "Почтовый сервис не подтвердил приём письма. Проверьте библиотеку Kindle перед повторной отправкой.", nil
	case err != nil:
		return "Не удалось отправить письмо через почтовый сервис.", nil
	default:
		return "Письмо отправлено на " + to, nil
	}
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
