package telegram

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

type searchResults struct {
	expires time.Time
	choices map[string]libraryChoice
}

type selections struct {
	mu    sync.Mutex
	users map[int64]searchResults
}

func (s *selections) store(id int64, choices []libraryChoice) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for user, cache := range s.users {
		if !cache.expires.After(now) {
			delete(s.users, user)
		}
	}
	cache := searchResults{expires: now.Add(15 * time.Minute), choices: make(map[string]libraryChoice, len(choices))}
	var keys []string
	for _, choice := range choices {
		key := "opds:" + rand.Text()
		cache.choices[key] = choice
		keys = append(keys, key)
	}
	s.users[id] = cache
	return keys
}

func (s *selections) take(id int64, key string) (libraryChoice, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cache := s.users[id]
	if !cache.expires.After(time.Now()) {
		delete(s.users, id)
		return libraryChoice{}, false
	}
	choice, ok := cache.choices[key]
	if choice.book != nil {
		delete(cache.choices, key)
	}
	return choice, ok
}

func (h *commands) help() string {
	if len(h.catalogs.Names()) == 0 {
		return accessGranted
	}
	return accessGranted + "\nПо названию: /search название. По автору и сериям: /author фамилия. Список библиотек: /libraries."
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
		return "Библиотеки OPDS:\n" + labelList(names) + "\nПо названию: /search название. По автору и сериям: /author фамилия.", nil, nil
	}
	if query == "" || len([]rune(query)) > 256 {
		return "Введите " + command + " и запрос длиной до 256 символов.", nil, nil
	}
	if command == "/author" {
		authors, failed := h.catalogs.SearchAuthors(ctx, query)
		if len(failed) == len(names) {
			return "Не удалось выполнить поиск авторов в библиотеках. Попробуйте позже.", nil, nil
		}
		menu := authorMenu(authors)
		if len(failed) > 0 {
			menu.heading += fmt.Sprintf("\nБиблиотек с ошибкой поиска: %d.", len(failed))
		}
		text, kb := h.renderMenu(id, menu)
		return text, kb, nil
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
	choices := make([]libraryChoice, 0, len(books))
	for _, b := range books {
		choices = append(choices, bookChoice(b))
	}
	keys := h.picks.store(id, choices)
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
	notice := "Кнопка устарела. Повторите /search или /author."
	var choice libraryChoice
	var ok bool
	if m != nil && m.Chat.Type == models.ChatTypePrivate && m.Chat.ID == q.From.ID && q.From.ID > 0 {
		choice, ok = h.picks.take(q.From.ID, q.Data)
		if ok {
			notice = ""
		}
	}
	if _, err := client.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: notice}); err != nil {
		h.logger.WarnContext(ctx, "Telegram callback acknowledgement failed", "error", telegramError("answerCallbackQuery", err))
	}
	if !ok {
		return
	}
	if choice.open != nil {
		h.openMenu(ctx, client, q.From.ID, choice)
		return
	}
	selected := choice.book
	to, text, err := h.kindleAddress(ctx, q.From.ID)
	if err == nil && text == "" {
		name := strings.NewReplacer("/", "-", "\\", "-").Replace(label(selected.Title, 80)) + selected.Extension
		text, err = h.deliverBooks(ctx, to, []bookSource{{name, selected.Library, "Не удалось скачать книгу из библиотеки.", selected.Download}})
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
