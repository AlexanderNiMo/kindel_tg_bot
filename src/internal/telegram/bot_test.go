package telegram

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/config"
)

func TestStartCommandAndShutdown(t *testing.T) {
	reply := make(chan string, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result string
		switch path.Base(r.URL.Path) {
		case "getMe":
			result = `{"ok":true,"result":{"id":7,"is_bot":true,"first_name":"Test"}}`
		case "getUpdates":
			if r.FormValue("offset") != "1" {
				<-r.Context().Done()
				return
			}
			result = `{"ok":true,"result":[{"update_id":10,"message":{"chat":{"id":42,"type":"private"},"text":"/start"}}]}`
		case "sendMessage":
			reply <- r.FormValue("chat_id") + " " + r.FormValue("text")
			result = `{"ok":true,"result":{"message_id":11}}`
		default:
			http.NotFound(w, r)
			return
		}
		if _, err := io.WriteString(w, result); err != nil {
			t.Errorf("write mock response: %v", err)
		}
	}))
	defer api.Close()

	var cfg config.Config
	cfg.Telegram.Token = "7:test"
	var client *bot.Bot
	app := fx.New(fx.NopLogger, fx.Supply(cfg, slog.Default()), Module, fx.Populate(&client))
	if err := app.Err(); err != nil {
		t.Fatal(err)
	}
	bot.WithServerURL(api.URL)(client)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if err := app.Stop(stopCtx); err != nil {
			t.Error(err)
		}
	}()

	select {
	case got := <-reply:
		if got != "42 Бот на связи." {
			t.Errorf("unexpected Telegram reply %q", got)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for /start reply")
	}
}
