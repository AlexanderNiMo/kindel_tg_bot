package telegram

import (
	"net/http"
	"strings"
	"testing"

	"kindell_send_tg_bot/src/internal/config"
)

func TestTelegramTransport(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://ignored.test")
	direct, err := telegramTransport(config.TelegramProxy{})
	if err != nil || direct.Proxy != nil {
		t.Fatal("expected a direct Telegram transport")
	}
	req, err := http.NewRequest(http.MethodGet, "https://api.telegram.org", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		p := config.TelegramProxy{URL: scheme + "://[::1]:1080", Username: "reader", Password: "p@ss:word"}
		tr, err := telegramTransport(p)
		if err != nil {
			t.Fatal(err)
		}
		u, err := tr.Proxy(req)
		if err != nil || u.Scheme != scheme || u.Host != "[::1]:1080" || u.User.Username() != p.Username {
			t.Fatal("wrong Telegram proxy")
		}
		if password, _ := u.User.Password(); password != p.Password {
			t.Fatal("incorrect proxy password")
		}
	}
	for _, p := range []config.TelegramProxy{
		{URL: "mtproto://host"}, {URL: "http://"}, {URL: "http://host:99999"}, {URL: "socks5://host:0"},
		{URL: "http://user:secret@host"}, {URL: "http://host/path"}, {URL: "http://%zz-secret"}, {Password: "secret"},
		{URL: "http://host", Password: "secret"},
	} {
		if _, err := telegramTransport(p); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("expected sanitized proxy configuration error")
		}
	}
}
