package storage

import (
	"path/filepath"
	"testing"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"kindell_send_tg_bot/src/internal/config"
)

func TestConcurrentRegistrationPreservesJSONB(t *testing.T) {
	var cfg config.Config
	cfg.Database.Path = filepath.Join(t.TempDir(), "users.db")
	var users *Users
	app := fxtest.New(t, fx.Supply(cfg), Module, fx.Populate(&users))
	app.RequireStart()
	defer app.RequireStop()
	ctx := t.Context()
	if err := users.Register(ctx, 42); err != nil {
		t.Fatal(err)
	}
	var initial string
	if err := users.db.QueryRow("SELECT json(settings) FROM users WHERE telegram_id=42 AND typeof(settings)='blob'").Scan(&initial); err != nil || initial != "{}" {
		t.Fatalf("default settings %q, err=%v", initial, err)
	}
	if _, err := users.db.Exec("UPDATE users SET settings=jsonb_set(settings,'$.test','saved') WHERE telegram_id=42"); err != nil {
		t.Fatal(err)
	}
	if err := users.SetKindleEmail(ctx, 42, "reader@kindle.com"); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- users.Register(ctx, 42) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := users.db.QueryRow("SELECT count(*) FROM users WHERE telegram_id=42 AND json_extract(settings,'$.test')='saved'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("saved rows=%d, err=%v", count, err)
	}
}
