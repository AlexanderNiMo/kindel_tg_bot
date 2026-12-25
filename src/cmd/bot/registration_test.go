package main

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"kindell_send_tg_bot/src/internal/epub"
)

type bookSelection string

type albumItem struct {
	group string
	id    int
	doc   models.Document
}

type message struct {
	user     int
	payload  any
	chatType string
}

func TestRegistrationAndRestart(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "bot.yaml")
	dbPath := filepath.Join(t.TempDir(), "bot.db")
	cfg := fmt.Sprintf("database: {path: %q}\nauth: {signing_key: %q}\n", dbPath, strings.Repeat("x", 32))
	cfg += "conversion: {online_metadata: {enabled: false}}\n"
	cfg += "download: {initial_backoff: 1ms}\n"
	box := openMailbox(t)
	cfg += fmt.Sprintf("smtp: {host: 127.0.0.1, port: %d, tls: none, from: sender@example.org, timeout: 5s}\n", box.port)
	t.Setenv("SMTP_PASSWORD", "")
	t.Setenv("TELEGRAM_PROXY_PASSWORD", "")
	if err := os.WriteFile(configPath, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_SIGNING_KEY", "")
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	issueToken := func(id string) string {
		t.Helper()
		var output bytes.Buffer
		cmd := newCommand()
		cmd.Writer = &output
		if err := cmd.Run(t.Context(), []string{"bot", "admin", "issue-token", "-config", configPath, "--telegram-id", id, "--ttl", "1h"}); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(output.String())
	}
	token := issueToken("42")
	secondToken := issueToken("44")
	t.Setenv("TELEGRAM_BOT_TOKEN", "7:test")
	updates := make(chan message)
	replies := make(chan string, 1)
	buttons := make(chan models.InlineKeyboardMarkup, 1)
	var nextID, lookups, downloads atomic.Int64
	book := testBook(t)
	fb2, err := os.ReadFile("../../../testdata/converters/chapters-and-note.fb2")
	if err != nil {
		t.Fatal(err)
	}
	const filename = "Рассказы.EPUB"
	doc := models.Document{FileID: "good", FileName: filename, FileSize: int64(len(book))}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result any
		switch path.Base(r.URL.Path) {
		case "getFile":
			lookups.Add(1)
			result = map[string]any{"file_id": r.FormValue("file_id"), "file_path": "books/" + r.FormValue("file_id")}
		case "good", "damaged", "oversized", "fiction":
			attempt := downloads.Add(1)
			switch path.Base(r.URL.Path) {
			case "good":
				if attempt == 1 {
					// Advertise a longer transfer, then drop the connection mid-body.
					w.Header().Set("Content-Length", strconv.Itoa(2*len(book)+1))
					_, _ = w.Write(bytes.Repeat([]byte("x"), 2*len(book)))
					return
				}
				_, _ = w.Write(book)
			case "fiction":
				_, _ = w.Write(fb2)
			case "damaged":
				_, _ = io.WriteString(w, "broken")
			case "oversized":
				w.(http.Flusher).Flush()
				_, _ = io.CopyN(w, zeroReader{}, 20_000_001)
			}
			return
		case "getMe":
			result = map[string]any{"id": 7, "is_bot": true, "first_name": "Mock"}
		case "getUpdates":
			_ = r.FormValue("offset") // Consume the body before waiting for cancellation.
			select {
			case <-r.Context().Done():
				return
			case m := <-updates:
				incoming := map[string]any{"from": map[string]any{"id": m.user}, "chat": map[string]any{"id": m.user, "type": m.chatType}}
				switch payload := m.payload.(type) {
				case string:
					incoming["text"] = payload
				case albumItem:
					incoming["media_group_id"] = payload.group
					incoming["message_id"] = payload.id
					incoming["document"] = payload.doc
				case models.Document:
					incoming["document"] = payload
				}
				if key, ok := m.payload.(bookSelection); ok {
					result = []any{map[string]any{"update_id": nextID.Add(1), "callback_query": map[string]any{"id": strconv.Itoa(m.user), "from": map[string]any{"id": m.user}, "data": string(key), "message": map[string]any{"date": 1, "chat": map[string]any{"id": m.user, "type": m.chatType}}}}}
				} else {
					result = []any{map[string]any{"update_id": nextID.Add(1), "message": incoming}}
				}
			}
		case "answerCallbackQuery":
			if text := r.FormValue("text"); strings.Contains(text, "устарела") {
				replies <- r.FormValue("callback_query_id") + " " + text
			}
			result = true
		case "sendMessage":
			if raw := r.FormValue("reply_markup"); raw != "" {
				var kb models.InlineKeyboardMarkup
				if err := json.Unmarshal([]byte(raw), &kb); err != nil {
					t.Error(err)
				}
				buttons <- kb
			}
			replies <- r.FormValue("chat_id") + " " + r.FormValue("text")
			result = map[string]int{"message_id": 1}
		default:
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result}); err != nil && r.Context().Err() == nil {
			t.Errorf("mock API: %v", err)
		}
	}))
	defer api.Close()
	start := func(t *testing.T, cfgPath, endpoint string, options ...fx.Option) {
		t.Helper()
		var client *bot.Bot
		app := fxtest.New(t, appOptions(cfgPath), fx.Populate(&client), fx.Options(options...))
		bot.WithServerURL(endpoint)(client)
		app.RequireStart()
		t.Cleanup(func() { app.RequireStop() })
	}
	check := func(t *testing.T, m message, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		select {
		case updates <- m:
		case <-ctx.Done():
			t.Fatal("bot did not poll")
		}
		select {
		case got := <-replies:
			if !strings.HasPrefix(got, strconv.Itoa(m.user)+" ") || !strings.Contains(got, want) {
				t.Fatalf("unexpected reply %q", got)
			}
		case <-ctx.Done():
			t.Fatal("bot did not reply")
		}
	}
	t.Run("first registration", func(t *testing.T) {
		start(t, configPath, api.URL)
		check(t, message{42, "/start", "private"}, "Ваш Telegram ID: 42")
		check(t, message{43, "/auth " + token, "private"}, "другого Telegram ID")
		check(t, message{43, "/start", "private"}, "Ваш Telegram ID: 43")
		expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
			Subject: "42", ExpiresAt: jwt.NewNumericDate(time.Unix(1, 0)),
		}).SignedString([]byte(strings.Repeat("x", 32)))
		if err != nil {
			t.Fatal(err)
		}
		check(t, message{42, "/auth " + expired, "private"}, "Срок действия токена истёк")
		check(t, message{42, "/auth broken", "private"}, "Недействительный токен")
		check(t, message{42, "/auth " + token, "group"}, "личный чат")
		check(t, message{42, "/start", "private"}, "Ваш Telegram ID: 42")
		check(t, message{42, "/auth " + token, "private"}, "Доступ активен.")
		check(t, message{42, "/auth", "private"}, "Доступ активен.")
		check(t, message{42, doc, "private"}, "/email")
		check(t, message{43, doc, "private"}, "/auth")
		if lookups.Load() != 0 || downloads.Load() != 0 {
			t.Fatal("file requested before address setup")
		}
	})
	t.Run("set and change private Kindle addresses", func(t *testing.T) {
		start(t, configPath, api.URL)
		check(t, message{43, "/email outsider@kindle.com", "private"}, "Ваш Telegram ID: 43")
		check(t, message{44, "/auth " + secondToken, "private"}, "Доступ активен.")
		check(t, message{44, "/email second@kindle.com", "private"}, "сохранён: second@kindle.com")
		check(t, message{42, "/email First@Kindle.Com", "private"}, "сохранён: First@kindle.com")
		check(t, message{42, "/email changed@kindle.com", "private"}, "сохранён: changed@kindle.com")
		check(t, message{42, "/email wrong@example.com", "private"}, "доменом @kindle.com")
		check(t, message{42, "/email group@kindle.com", "group"}, "личный чат")
	})
	t.Run("EPUB delivery", func(t *testing.T) {
		logFile, err := os.CreateTemp(t.TempDir(), "bot.log")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = logFile.Close() })
		start(t, configPath, api.URL, fx.Replace(slog.New(slog.NewJSONHandler(logFile, nil))))
		skip := doc
		skip.FileSize = 20_000_001
		check(t, message{42, skip, "private"}, "20 МБ")
		skip.FileName = "book.pdf"
		check(t, message{42, skip, "private"}, "FB2 или EPUB")
		check(t, message{42, doc, "group"}, "личный чат")
		if lookups.Load() != 0 {
			t.Fatal("unexpected getFile")
		}
		check(t, message{42, doc, "private"}, "Письмо отправлено на changed@kindle.com")
		box.checkBook(t, "changed@kindle.com", filename, book)
		if downloads.Load() != 2 {
			t.Fatalf("expected one retry of the interrupted Telegram download, got %d attempts", downloads.Load())
		}
		check(t, message{44, doc, "private"}, "Письмо отправлено на second@kindle.com")
		box.checkBook(t, "second@kindle.com", filename, book)
		bad := doc
		bad.FileID = "missing"
		check(t, message{42, bad, "private"}, "Не удалось скачать книгу")
		bad.FileID = "damaged"
		check(t, message{42, bad, "private"}, "Не удалось проверить EPUB")
		bad.FileID = "oversized"
		for _, size := range []int64{0, 10} {
			bad.FileSize = size
			check(t, message{42, bad, "private"}, "20 МБ")
		}
		if box.connections.Load() != 2 {
			t.Fatal("invalid book reached SMTP")
		}
		box.mode.Store("reject")
		check(t, message{42, doc, "private"}, "Не удалось отправить")
		box.mode.Store("drop")
		check(t, message{42, doc, "private"}, "не подтвердил")
		if box.connections.Load() != 4 {
			t.Fatal("unexpected SMTP retries")
		}
		checkDeliveryFailureLogs(t, logFile.Name())
		remaining, err := filepath.Glob(filepath.Join(tmp, "kindle-book-*"))
		if err != nil || len(remaining) != 0 {
			t.Fatalf("temporary files %v, err=%v", remaining, err)
		}
	})
	t.Run("FB2 delivery", func(t *testing.T) {
		// The API address has no listening server. Every Telegram request, including
		// the file download, must arrive at this authenticated proxy for delivery to succeed.
		const host = "127.0.0.1:0"
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !r.URL.IsAbs() || r.URL.Host != host || r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("reader:test-password")) {
				t.Error("unexpected proxy destination or credentials")
				w.WriteHeader(http.StatusProxyAuthRequired)
				return
			}
			api.Config.Handler.ServeHTTP(w, r)
		}))
		t.Cleanup(proxy.Close)
		cfgPath := filepath.Join(t.TempDir(), "proxy.yaml")
		if err := os.WriteFile(cfgPath, []byte(cfg+fmt.Sprintf("telegram: {proxy: {url: %q, username: reader}}\n", proxy.URL)), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TELEGRAM_PROXY_PASSWORD", "test-password")
		start(t, cfgPath, "http://"+host)
		checkFB2Delivery(t, box, tmp, func(t *testing.T, doc models.Document, want string) { check(t, message{42, doc, "private"}, want) })
	})
	t.Run("album delivers one message with all EPUB attachments", func(t *testing.T) {
		installTestConverters(t)
		start(t, configPath, api.URL)
		before := box.connections.Load()
		box.mode.Store("accept")
		first := message{42, albumItem{"books", 22, models.Document{FileName: "Рассказы.fb2", FileID: "fiction"}}, "private"}
		updates <- first
		updates <- first
		check(t, message{42, albumItem{"books", 21, doc}, "private"}, "Книг во вложении: 2")
		got := box.readBooks(t, "changed@kindle.com", filename, "Рассказы (2).epub")
		if !bytes.Equal(got[0], book) {
			t.Fatal("original EPUB changed")
		}
		if err := epub.Validate3(bytes.NewReader(got[1]), int64(len(got[1]))); err != nil {
			t.Fatal(err)
		}
		updates <- message{42, albumItem{"broken", 31, doc}, "private"}
		check(t, message{42, albumItem{"broken", 32, models.Document{FileName: "broken.epub", FileID: "damaged"}}, "private"}, "Книга 2 из 2. Не удалось проверить EPUB")
		if box.connections.Load() != before+1 {
			t.Fatal("unexpected SMTP transaction count")
		}
	})
	t.Run("album exceeding encoded message limit", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "small.yaml")
		// The raw books fit. Base64 and the MIME envelope exceed the configured budget.
		limited := strings.Replace(cfg, "smtp: {", fmt.Sprintf("smtp: {max_album_bytes: %d, ", 2*len(book)), 1)
		if err := os.WriteFile(cfgPath, []byte(limited), 0600); err != nil {
			t.Fatal(err)
		}
		start(t, cfgPath, api.URL)
		box.mode.Store("abort")
		updates <- message{42, albumItem{"large", 41, doc}, "private"}
		check(t, message{42, albumItem{"large", 42, doc}, "private"}, "Разделите книги")
		if len(box.data) != 0 {
			t.Fatal("oversized message accepted")
		}
	})
	t.Run("OPDS search and Kindle delivery", func(t *testing.T) {
		box.mode.Store("accept")
		var requests, acquisitions atomic.Int32
		lib := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			switch r.URL.Path {
			case "/opds":
				_, _ = io.WriteString(w, `<feed><link rel="search" href="open.xml" type="application/opensearchdescription+xml"/><link rel="search" href="directory?q={searchTerms}" type="application/atom+xml"/></feed>`)
			case "/open.xml":
				_, _ = io.WriteString(w, `<OpenSearchDescription><Url type="application/atom+xml" template="search?q={searchTerms}"/></OpenSearchDescription>`)
			case "/search":
				if r.URL.Query().Get("q") != "рассказы" {
					t.Error("wrong OPDS search terms")
				}
				_, _ = io.WriteString(w, `<feed><entry><title>Рассказы</title><author><name>Автор</name></author><link rel="http://opds-spec.org/acquisition" href="book" type="application/epub+zip"/></entry></feed>`)
			case "/directory":
				if r.URL.Query().Get("q") != "Лев" {
					t.Error("wrong author search terms")
				}
				_, _ = io.WriteString(w, `<feed><entry><id>tag:search:author</id><title>Поиск авторов</title><link href="people" type="application/atom+xml"/></entry></feed>`)
			case "/people":
				_, _ = io.WriteString(w, `<feed><entry><title>Лев Первый</title><link href="other"/></entry><entry><title>Лев Второй</title><link href="writer"/></entry></feed>`)
			case "/writer":
				_, _ = io.WriteString(w, `<feed><entry><title>Об авторе</title><link href="bio"/></entry><entry><id>tag:author:2:sequences</id><title>Книги по сериям</title><link href="series"/></entry></feed>`)
			case "/series":
				_, _ = io.WriteString(w, `<feed><link rel="next" href="more"/><entry><title>Первая серия</title><link href="different"/></entry></feed>`)
			case "/more":
				_, _ = io.WriteString(w, `<feed><entry><title>Вторая серия</title><link href="volumes"/></entry></feed>`)
			case "/volumes":
				_, _ = io.WriteString(w, `<feed><entry><title>Том первый</title><link rel="http://opds-spec.org/acquisition" href="book" type="application/epub+zip"/></entry></feed>`)
			case "/book":
				if acquisitions.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write(book)
			default:
				http.NotFound(w, r)
			}
		}))
		defer lib.Close()
		cfgPath := filepath.Join(t.TempDir(), "opds.yaml")
		if err := os.WriteFile(cfgPath, []byte(cfg+fmt.Sprintf("opds:\n  catalogs:\n    - name: Полка\n      url: %s/opds\n", lib.URL)), 0600); err != nil {
			t.Fatal(err)
		}
		start(t, cfgPath, api.URL)
		check(t, message{43, "/search книга", "private"}, "Ваш Telegram ID")
		check(t, message{42, "/search книга", "group"}, "личный чат")
		check(t, message{42, "/libraries", "private"}, "Полка")
		if requests.Load() != 0 {
			t.Fatal("unexpected OPDS request before authorized search")
		}
		check(t, message{42, "/search рассказы", "private"}, "Рассказы — Автор (Полка, EPUB)")
		var kb models.InlineKeyboardMarkup
		select {
		case kb = <-buttons:
		case <-time.After(time.Second):
			t.Fatal("missing OPDS selection keyboard")
		}
		if len(kb.InlineKeyboard) != 1 || len(kb.InlineKeyboard[0]) != 1 {
			t.Fatal("unexpected OPDS keyboard")
		}
		key := bookSelection(kb.InlineKeyboard[0][0].CallbackData)
		check(t, message{44, key, "private"}, "устарела")
		check(t, message{42, key, "private"}, "Письмо отправлено на changed@kindle.com")
		box.checkBook(t, "changed@kindle.com", "Рассказы.epub", book)
		check(t, message{42, key, "private"}, "устарела")
		if requests.Load() != 5 || acquisitions.Load() != 2 {
			t.Fatalf("unexpected OPDS request count: %d", requests.Load())
		}
		button := func(name string) bookSelection {
			t.Helper()
			select {
			case kb := <-buttons:
				for _, row := range kb.InlineKeyboard {
					for _, btn := range row {
						if strings.Contains(btn.Text, name) {
							return bookSelection(btn.CallbackData)
						}
					}
				}
				t.Fatalf("missing button %s", name)
			case <-time.After(time.Second):
				t.Fatal("missing author keyboard")
			}
			return ""
		}
		check(t, message{43, "/author Лев", "private"}, "Ваш Telegram ID")
		check(t, message{42, "/author Лев", "group"}, "личный чат")
		check(t, message{42, "/author Лев", "private"}, "Выберите автора")
		authorKey := button("Лев Второй")
		check(t, message{44, authorKey, "private"}, "устарела")
		check(t, message{42, authorKey, "private"}, "Серии автора «Лев Второй»")
		check(t, message{42, button("Дальше"), "private"}, "Серии автора «Лев Второй»")
		check(t, message{42, button("Вторая серия"), "private"}, "Книги серии «Вторая серия»")
		check(t, message{42, button("Назад"), "private"}, "Серии автора")
		check(t, message{42, button("Вторая серия"), "private"}, "Книги серии")
		bookKey := button("Том первый")
		check(t, message{42, bookKey, "private"}, "Письмо отправлено на changed@kindle.com")
		box.checkBook(t, "changed@kindle.com", "Том первый.epub", book)
		check(t, message{42, bookKey, "private"}, "устарела")

	})
	t.Run("restart with existing database", func(t *testing.T) {
		// Even invalidating every outstanding token leaves registered users authenticated.
		t.Setenv("AUTH_SIGNING_KEY", strings.Repeat("y", 32))
		start(t, configPath, api.URL)
		check(t, message{42, "/start", "private"}, "Доступ активен.")
		check(t, message{43, "/start", "private"}, "Ваш Telegram ID: 43")

		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		for id, want := range map[int]string{42: "changed@kindle.com", 44: "second@kindle.com"} {
			var got string
			err := db.QueryRowContext(t.Context(), "SELECT json_extract(settings, '$.kindle_email') FROM users WHERE telegram_id = ?", id).Scan(&got)
			if err != nil || got != want {
				t.Errorf("user %d after restart: email=%q, err=%v, want %q", id, got, err, want)
			}
		}
	})
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func testBook(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	for _, entry := range []struct{ name, content string }{
		{"mimetype", "application/epub+zip"},
		{"META-INF/container.xml", `<container><rootfiles><rootfile full-path="Book.opf"/></rootfiles></container>`},
		{"Book.opf", `<package version="3.0" xmlns="http://www.idpf.org/2007/opf"><metadata/><manifest/><spine/></package>`},
	} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: entry.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, entry.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
