package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	const document = "log:\n  level: warn\ntelegram:\n  token: yaml-token\n"
	for _, tc := range []struct {
		name, yaml, env, wantToken, wantError string
	}{
		{"empty env keeps YAML", document, "", "yaml-token", ""},
		{"env overrides secret", document, "env-token", "env-token", ""},
		{"env supplies missing secret", "log: {level: warn}", "env-token", "env-token", ""},
		{"admin without telegram", "log: {level: warn}", "", "", ""},
		{"zero download attempts", document + "download: {max_attempts: 0}", "", "", "download.max_attempts"},
		{"zero download timeout", document + "download: {attempt_timeout: 0s}", "", "", "download.attempt_timeout"},
		{"negative backoff", document + "download: {initial_backoff: -1s}", "", "", "download.initial_backoff"},
		{"backoff cap below initial", document + "download: {max_backoff: 500ms}", "", "", "download.max_backoff"},
		{"unknown key", document + "typo: bad\n", "", "", "invalid YAML"},
		{"unknown level", "log: {level: loud}", "token", "", "log.level"},
		{"extra document", document + "---\nsecret: accidental", "", "", "single YAML"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TELEGRAM_BOT_TOKEN", tc.env)
			t.Setenv("LOG_LEVEL", "debug")
			cfg, err := Load(path)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected error containing %q, got %v", tc.wantError, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Download != (Download{MaxAttempts: 20, AttemptTimeout: 5 * time.Minute, InitialBackoff: time.Second, MaxBackoff: time.Minute}) {
				t.Fatalf("unexpected download defaults: %+v", cfg.Download)
			}
			if cfg.Telegram.Token != tc.wantToken || cfg.Log.Level != slog.LevelWarn {
				t.Fatal("incorrect token precedence or log level")
			}
		})
	}
}

func TestSMTPPasswordOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("smtp: {host: mail.example.org, password: yaml-password}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SMTP_HOST", "ignored.example.org")
	for _, tc := range []struct{ env, want string }{{"", "yaml-password"}, {"env-password", "env-password"}} {
		t.Setenv("SMTP_PASSWORD", tc.env)
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SMTP.Password != tc.want || cfg.SMTP.Host != "mail.example.org" {
			t.Fatal("incorrect SMTP configuration precedence")
		}
	}
}

func TestConversionSettings(t *testing.T) {
	for _, tc := range []struct {
		yaml     string
		attempts int
		timeout  time.Duration
	}{
		{"{}", 2, time.Minute},
		{"conversion: {max_attempts: 1, attempt_timeout: 7s}", 1, 7 * time.Second},
		{"conversion: {max_attempts: 0}", 0, 0},
		{"conversion: {online_metadata: {enabled: true, timeout: 0s}}", 0, 0},
		{"conversion: {attempt_timeout: -1s}", 0, 0},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(tc.yaml), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if tc.attempts == 0 {
			if err == nil {
				t.Fatal("accepted invalid settings")
			}
			continue
		}
		if err != nil || cfg.Conversion.MaxAttempts != tc.attempts || cfg.Conversion.AttemptTimeout != tc.timeout {
			t.Fatalf("%s: %+v, %v", tc.yaml, cfg.Conversion, err)
		}
	}
}

func TestTelegramProxyPasswordOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("telegram: {proxy: {url: 'http://proxy.test:8080', username: reader, password: yaml-password}}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TELEGRAM_PROXY_URL", "http://ignored.test")
	for _, tc := range []struct{ env, want string }{{"", "yaml-password"}, {"secret-password", "secret-password"}} {
		t.Setenv("TELEGRAM_PROXY_PASSWORD", tc.env)
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Telegram.Proxy != (Proxy{URL: "http://proxy.test:8080", Username: "reader", Password: tc.want}) {
			t.Fatal("incorrect Telegram proxy configuration precedence")
		}
	}
}

func TestCatalogProxyPasswordOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	data := `opds:
  catalogs:
    - name: First
      proxy: {url: "http://proxy.test", username: user, password: first, password_env: FIRST_LIBRARY_PASSWORD}
    - name: Second
      proxy: {url: "socks5://proxy.test", username: user, password: second, password_env: SECOND_LIBRARY_PASSWORD}
    - name: Direct
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FIRST_LIBRARY_PASSWORD", "override")
	t.Setenv("SECOND_LIBRARY_PASSWORD", "")
	t.Setenv("TELEGRAM_PROXY_PASSWORD", "telegram")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	catalogs := cfg.OPDS.Catalogs
	if catalogs[0].Proxy.Password != "override" || catalogs[1].Proxy.Password != "second" || catalogs[2].Proxy != (CatalogProxy{}) || cfg.Telegram.Proxy.Password != "telegram" {
		t.Fatal("incorrect proxy password precedence or isolation")
	}
}
