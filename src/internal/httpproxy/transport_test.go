package httpproxy

import (
	"net/http"
	"strings"
	"testing"

	"kindell_send_tg_bot/src/internal/config"
)

func TestNewTransport(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://ignored.test")
	direct, err := NewTransport(config.Proxy{})
	if err != nil || direct.Proxy != nil {
		t.Fatal("expected a direct transport")
	}
	req, err := http.NewRequest(http.MethodGet, "https://api.telegram.org", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		p := config.Proxy{URL: scheme + "://[::1]:1080", Username: "reader", Password: "p@ss:word"}
		tr, err := NewTransport(p)
		if err != nil {
			t.Fatal(err)
		}
		u, err := tr.Proxy(req)
		if err != nil || u.Scheme != scheme || u.Host != "[::1]:1080" || u.User.Username() != p.Username {
			t.Fatal("wrong proxy")
		}
		if password, _ := u.User.Password(); password != p.Password {
			t.Fatal("incorrect proxy password")
		}
	}
	for _, p := range []config.Proxy{
		{URL: "mtproto://host"}, {URL: "http://"}, {URL: "http://host:99999"}, {URL: "socks5://host:0"},
		{URL: "http://user:secret@host"}, {URL: "http://host/path"}, {URL: "http://%zz-secret"}, {Password: "secret"},
		{URL: "http://host", Password: "secret"},
	} {
		if _, err := NewTransport(p); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("expected sanitized proxy configuration error")
		}
	}
}
