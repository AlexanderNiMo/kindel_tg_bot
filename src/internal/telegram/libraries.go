package telegram

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"kindell_send_tg_bot/src/internal/opds"
)

type searchResults struct {
	expires time.Time
	books   map[string]opds.Book
}

type selections struct {
	mu    sync.Mutex
	users map[int64]searchResults
}

func (s *selections) store(id int64, books []opds.Book) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for user, cache := range s.users {
		if !cache.expires.After(now) {
			delete(s.users, user)
		}
	}
	cache := searchResults{expires: now.Add(15 * time.Minute), books: make(map[string]opds.Book, len(books))}
	var keys []string
	for _, b := range books {
		key := "opds:" + rand.Text()
		cache.books[key] = b
		keys = append(keys, key)
	}
	s.users[id] = cache
	return keys
}

func (s *selections) take(id int64, key string) (opds.Book, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cache := s.users[id]
	if !cache.expires.After(time.Now()) {
		delete(s.users, id)
		return opds.Book{}, false
	}
	b, ok := cache.books[key]
	delete(cache.books, key)
	return b, ok
}

func (h *commands) help() string {
	if len(h.catalogs.Names()) == 0 {
		return accessGranted
	}
	return accessGranted + "\nПоиск книг: /search запрос. Список библиотек: /libraries."
}

func label(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	runes := []rune(strings.Join(strings.Fields(s), " "))
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return string(runes)
}

func (h *commands) libraryCommand(ctx context.Context, id int64, command, query string) (string, *models.InlineKeyboardMarkup, error) {
	ok, err := h.users.Registered(ctx, id)
	if err != nil {
		return "", nil, fmt.Errorf("check OPDS access: %w", err)
	}
	if !ok {
		return registrationHint(id), nil, nil
	}
	names := h.catalogs.Names()
	if len(names) == 0 {
		return "Администратор ещё не подключил библиотеки OPDS.", nil, nil
	}
	if command == "/libraries" {
		return "Библиотеки OPDS:\n" + labelList(names) + "\nДля поиска введите /search запрос.", nil, nil
	}
	if query == "" || len([]rune(query)) > 256 {
		return "Введите /search и запрос длиной до 256 символов.", nil, nil
	}
	books, failed := h.catalogs.Search(ctx, query)
	if len(failed) == len(names) {
		return "Не удалось выполнить поиск в библиотеках. Попробуйте позже.", nil, nil
	}
	var msg strings.Builder
	if len(books) == 0 {
		msg.WriteString("Книги в формате EPUB или FB2 не найдены.")
	} else {
		msg.WriteString("Выберите книгу для отправки на Kindle:")
	}
	if len(failed) > 0 {
		fmt.Fprintf(&msg, "\nБиблиотек с ошибкой поиска: %d.", len(failed))
	}
	if len(books) == 0 {
		return msg.String(), nil, nil
	}
	keys := h.picks.store(id, books)
	kb := &models.InlineKeyboardMarkup{}
	for i, b := range books {
		fmt.Fprintf(&msg, "\n%d. %s", i+1, label(b.Title, 72))
		if b.Author != "" {
			fmt.Fprintf(&msg, " — %s", label(b.Author, 40))
		}
		fmt.Fprintf(&msg, " (%s, %s)", label(b.Library, 32), strings.ToUpper(b.Extension[1:]))
		kb.InlineKeyboard = append(kb.InlineKeyboard, []models.InlineKeyboardButton{{Text: fmt.Sprintf("%d. %s", i+1, label(b.Title, 40)), CallbackData: keys[i]}})
	}
	return msg.String(), kb, nil
}

func labelList(names []string) string {
	var lines []string
	var size int
	for _, name := range names {
		if size+len(name) > 3600 {
			lines = append(lines, "…")
			break
		}
		lines = append(lines, name)
		size += len(name) + 1
	}
	return strings.Join(lines, "\n")
}

func (h *commands) handleSelection(ctx context.Context, client *bot.Bot, q *models.CallbackQuery) {
	if !strings.HasPrefix(q.Data, "opds:") {
		return
	}
	m := q.Message.Message
	notice := "Кнопка устарела. Повторите /search."
	var selected opds.Book
	var ok bool
	if m != nil && m.Chat.Type == models.ChatTypePrivate && m.Chat.ID == q.From.ID && q.From.ID > 0 {
		selected, ok = h.picks.take(q.From.ID, q.Data)
		if ok {
			notice = "Проверяю книгу…"
		}
	}
	if _, err := client.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: notice}); err != nil {
		h.logger.WarnContext(ctx, "Telegram callback acknowledgement failed", "error", telegramError("answerCallbackQuery", err))
	}
	if !ok {
		return
	}
	to, text, err := h.kindleAddress(ctx, q.From.ID)
	if err == nil && text == "" {
		name := strings.NewReplacer("/", "-", "\\", "-").Replace(label(selected.Title, 80)) + selected.Extension
		text, err = h.deliverBook(ctx, to, name, "Не удалось скачать книгу из библиотеки.", func(w io.Writer) (int64, error) { return selected.Download(ctx, w) })
	}
	if err != nil {
		h.logger.ErrorContext(ctx, "OPDS delivery failed", "library", selected.Library, "error", err)
		if text == "" {
			text = "Не удалось прочитать настройки пользователя. Попробуйте позже."
		}
	}
	if _, err := client.SendMessage(ctx, &bot.SendMessageParams{ChatID: q.From.ID, Text: text}); err != nil {
		h.logger.ErrorContext(ctx, "Telegram reply failed", "error", telegramError("sendMessage", err))
	}
}
