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

	"kindell_send_tg_bot/src/internal/auth"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/conversion"
	"kindell_send_tg_bot/src/internal/logging"
	"kindell_send_tg_bot/src/internal/mailer"
	"kindell_send_tg_bot/src/internal/storage"
	"kindell_send_tg_bot/src/internal/telegram"
)

type message struct {
	user     int
	payload  any
	chatType string
}

func TestRegistrationAndRestart(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "bot.yaml")
	dbPath := filepath.Join(t.TempDir(), "bot.db")
	cfg := fmt.Sprintf("database: {path: %q}\nauth: {signing_key: %q}\n", dbPath, strings.Repeat("x", 32))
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
			downloads.Add(1)
			switch path.Base(r.URL.Path) {
			case "good":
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
				case models.Document:
					incoming["document"] = payload
				}
				result = []any{map[string]any{"update_id": nextID.Add(1), "message": incoming}}
			}
		case "sendMessage":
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
	start := func(t *testing.T, cfgPath, endpoint string) {
		t.Helper()
		var client *bot.Bot
		app := fxtest.New(t, config.Module(cfgPath), logging.Module, storage.Module, auth.Module, mailer.Module, conversion.Module, telegram.Module, fx.Populate(&client))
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
		start(t, configPath, api.URL)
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
