package telegram

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/go-telegram/bot/models"
)

type albumKey struct {
	chat, user int64
	group      string
	single     int
}

type album struct {
	key   albumKey
	docs  map[int]*models.Document
	ready time.Time
}

type documentUpdate struct {
	message *models.Message
	result  chan string
}

type documentQueue struct {
	quiet    time.Duration
	incoming chan documentUpdate
}

func (q *documentQueue) submit(ctx context.Context, m *models.Message) string {
	u := documentUpdate{m, make(chan string, 1)}
	select {
	case q.incoming <- u:
	case <-ctx.Done():
		return ""
	}
	select {
	case result := <-u.result:
		return result
	case <-ctx.Done():
		return ""
	}
}

// A single collector owns pending albums. Delivery runs on a separate worker so
// slow downloads do not prevent the collector from seeing the next document.
func (q *documentQueue) run(ctx context.Context, deliver func(album)) {
	jobs := make(chan album)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for a := range jobs {
			if ctx.Err() == nil {
				deliver(a)
			}
		}
	}()
	defer func() { close(jobs); <-done }()
	pending := make(map[albumKey]*album)
	closed := make(map[albumKey]closedAlbum)
	for ctx.Err() == nil {
		var next *album
		for _, a := range pending {
			if next == nil || a.ready.Before(next.ready) {
				next = a
			}
		}
		var send chan album
		var job album
		var timer *time.Timer
		var wake <-chan time.Time
		if next != nil {
			if delay := time.Until(next.ready); delay > 0 {
				timer = time.NewTimer(delay)
				wake = timer.C
			} else {
				send, job = jobs, *next
			}
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case send <- job:
			delete(pending, job.key)
			if job.key.group != "" {
				ids := make(map[int]bool, len(job.docs))
				for id := range job.docs {
					ids[id] = true
				}
				closed[job.key] = closedAlbum{time.Now().Add(15 * time.Minute), ids}
			}
		case u := <-q.incoming:
			u.result <- q.add(u.message, pending, closed)
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

type closedAlbum struct {
	expires time.Time
	ids     map[int]bool
}

func (q *documentQueue) add(m *models.Message, pending map[albumKey]*album, closed map[albumKey]closedAlbum) string {
	key := albumKey{chat: m.Chat.ID, user: m.From.ID, group: m.MediaGroupID}
	wait := q.quiet
	if key.group == "" {
		key.single = m.ID
		wait = 0
	}
	now := time.Now()
	maps.DeleteFunc(closed, func(_ albumKey, c closedAlbum) bool { return !now.Before(c.expires) })
	result := ""
	a := pending[key]
	c, sealed := closed[key]
	switch {
	case sealed:
		if c.ids != nil && !c.ids[m.ID] {
			result = "Этот файл пришёл после закрытия альбома. Отправьте его отдельно."
		}
	case a == nil && len(pending) >= 32:
		result = "Очередь отправки заполнена. Пришлите книги ещё раз позже."
		if key.group != "" {
			closed[key] = closedAlbum{expires: now.Add(15 * time.Minute)}
		}
	default:
		if a == nil {
			a = &album{key: key, docs: make(map[int]*models.Document)}
			pending[key] = a
		}
		if _, seen := a.docs[m.ID]; !seen {
			a.docs[m.ID] = m.Document
			a.ready = now.Add(wait)
		}
	}
	return result
}

func (a album) documents() []*models.Document {
	ids := slices.Sorted(maps.Keys(a.docs))
	docs := make([]*models.Document, 0, len(ids))
	for _, id := range ids {
		docs = append(docs, a.docs[id])
	}
	return docs
}
