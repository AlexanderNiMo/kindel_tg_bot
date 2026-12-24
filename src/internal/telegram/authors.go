package telegram

import (
	"context"
	"fmt"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"kindell_send_tg_bot/src/internal/opds"
)

type libraryChoice struct {
	label string
	book  *opds.Book
	open  func(context.Context) (libraryMenu, error)
}

type libraryMenu struct {
	heading string
	choices []libraryChoice
	next    func(context.Context) (libraryMenu, error)
	back    *libraryMenu
}

func bookChoice(b opds.Book) libraryChoice {
	return libraryChoice{label: label(b.Title, 60) + " (" + b.Extension[1:] + ")", book: &b}
}

func pageMenu[T any](heading, empty string, page opds.Page[T], choice func(T) libraryChoice) libraryMenu {
	m := libraryMenu{heading: heading}
	for _, item := range page.Items {
		m.choices = append(m.choices, choice(item))
	}
	if page.Next != nil {
		m.next = func(ctx context.Context) (libraryMenu, error) {
			next, err := page.Next(ctx)
			if err != nil {
				return libraryMenu{}, err
			}
			return pageMenu(heading, empty, next, choice), nil
		}
	} else if len(m.choices) == 0 {
		m.heading += "\n" + empty
	}
	return m
}

func authorMenu(authors opds.Page[opds.Author]) libraryMenu {
	return pageMenu("Выберите автора:", "Авторы не найдены.", authors, func(a opds.Author) libraryChoice {
		return libraryChoice{label: label(a.Name, 55) + " · " + label(a.Library, 24), open: func(ctx context.Context) (libraryMenu, error) {
			series, err := a.Series(ctx)
			if err != nil {
				return libraryMenu{}, fmt.Errorf("read author series: %w", err)
			}
			return seriesMenu(a.Name, series), nil
		}}
	})
}

func seriesMenu(author string, series opds.Page[opds.Series]) libraryMenu {
	return pageMenu("Серии автора «"+label(author, 90)+"»:", "Библиотека не указала серии этого автора.", series, func(s opds.Series) libraryChoice {
		return libraryChoice{label: label(s.Name, 70), open: func(ctx context.Context) (libraryMenu, error) {
			books, err := s.Books(ctx)
			if err != nil {
				return libraryMenu{}, fmt.Errorf("read series books: %w", err)
			}
			return pageMenu("Книги серии «"+label(s.Name, 90)+"». Выберите книгу для отправки на Kindle:", "Доступных книг в формате EPUB или FB2 нет.", books, bookChoice), nil
		}}
	})
}

func (h *commands) renderMenu(id int64, m libraryMenu) (string, *models.InlineKeyboardMarkup) {
	n := min(opds.ResultLimit, len(m.choices))
	choices := append([]libraryChoice(nil), m.choices[:n]...)
	next := m.next
	if n < len(m.choices) {
		rest := m
		rest.choices = m.choices[n:]
		next = func(context.Context) (libraryMenu, error) { return rest, nil }
	}
	if next != nil {
		choices = append(choices, libraryChoice{label: "Дальше →", open: next})
	}
	for i, c := range choices {
		if c.open != nil {
			choices[i].open = func(ctx context.Context) (libraryMenu, error) {
				child, err := c.open(ctx)
				child.back = &m
				return child, err
			}
		}
	}
	if m.back != nil {
		choices = append(choices, libraryChoice{label: "← Назад", open: func(context.Context) (libraryMenu, error) { return *m.back, nil }})
	}
	keys := h.picks.store(id, choices)
	if len(keys) == 0 {
		return m.heading, nil
	}
	kb := &models.InlineKeyboardMarkup{}
	for i, c := range choices {
		kb.InlineKeyboard = append(kb.InlineKeyboard, []models.InlineKeyboardButton{{Text: c.label, CallbackData: keys[i]}})
	}
	return m.heading, kb
}

func (h *commands) openMenu(ctx context.Context, client *bot.Bot, id int64, choice libraryChoice) {
	params := &bot.SendMessageParams{ChatID: id}
	registered, err := h.users.Registered(ctx, id)
	switch {
	case err != nil:
		params.Text = "Не удалось проверить регистрацию. Попробуйте позже."
	case !registered:
		params.Text = registrationHint(id)
	default:
		browseCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var m libraryMenu
		m, err = choice.open(browseCtx)
		if err != nil {
			params.Text = "Не удалось открыть список в библиотеке. Попробуйте ещё раз."
		} else {
			text, kb := h.renderMenu(id, m)
			params.Text = text
			if kb != nil {
				params.ReplyMarkup = kb
			}
		}
	}
	if err != nil {
		h.logger.ErrorContext(ctx, "Browsing OPDS catalog failed", "error", err)
	}
	if _, err := client.SendMessage(ctx, params); err != nil {
		h.logger.ErrorContext(ctx, "Telegram reply failed", "error", telegramError("sendMessage", err))
	}
}
