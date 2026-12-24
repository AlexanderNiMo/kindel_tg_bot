package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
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
	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"kindell_send_tg_bot/src/internal/auth"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/logging"
	"kindell_send_tg_bot/src/internal/storage"
	"kindell_send_tg_bot/src/internal/telegram"
)

type message struct {
	user     int
	text     string
	chatType string
}

func TestRegistrationAndRestart(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "bot.yaml")
	dbPath := filepath.Join(t.TempDir(), "bot.db")
	cfg := fmt.Sprintf("database: {path: %q}\nauth: {signing_key: %q}\n", dbPath, strings.Repeat("x", 32))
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
	var nextID atomic.Int64
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result any
		switch path.Base(r.URL.Path) {
		case "getMe":
			result = map[string]any{"id": 7, "is_bot": true, "first_name": "Mock"}
		case "getUpdates":
			_ = r.FormValue("offset") // Consume the body before waiting for cancellation.
			select {
			case <-r.Context().Done():
				return
			case m := <-updates:
				result = []any{map[string]any{"update_id": nextID.Add(1), "message": map[string]any{"from": map[string]any{"id": m.user}, "chat": map[string]any{"id": m.user, "type": m.chatType}, "text": m.text}}}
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
	start := func(t *testing.T) {
		t.Helper()
		var client *bot.Bot
		app := fxtest.New(t, config.Module(configPath), logging.Module, storage.Module, auth.Module, telegram.Module, fx.Populate(&client))
		bot.WithServerURL(api.URL)(client)
		app.RequireStart()
		t.Cleanup(func() { app.RequireStop() })
	}
	check := func(t *testing.T, m message, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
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
		start(t)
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
	})
	t.Run("set and change private Kindle addresses", func(t *testing.T) {
		start(t)
		check(t, message{43, "/email outsider@kindle.com", "private"}, "Ваш Telegram ID: 43")
		check(t, message{44, "/auth " + secondToken, "private"}, "Доступ активен.")
		check(t, message{44, "/email second@kindle.com", "private"}, "сохранён: second@kindle.com")
		check(t, message{42, "/email First@Kindle.Com", "private"}, "сохранён: First@kindle.com")
		check(t, message{42, "/email changed@kindle.com", "private"}, "сохранён: changed@kindle.com")
		check(t, message{42, "/email wrong@example.com", "private"}, "доменом @kindle.com")
		check(t, message{42, "/email group@kindle.com", "group"}, "личный чат")
	})
	t.Run("restart with existing database", func(t *testing.T) {
		// Even invalidating every outstanding token leaves registered users authenticated.
		t.Setenv("AUTH_SIGNING_KEY", strings.Repeat("y", 32))
		start(t)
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
