package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.uber.org/fx"
	_ "modernc.org/sqlite"

	"kindell_send_tg_bot/src/internal/config"
)

var Module = fx.Module("storage", fx.Provide(newUsers))

func newUsers(lc fx.Lifecycle, cfg config.Config) (*Users, error) {
	path := cfg.Database.Path
	if path == "" {
		return nil, errors.New("database.path is required")
	}
	users := &Users{}
	lc.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return fmt.Errorf("create database directory: %w", err)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				return fmt.Errorf("open SQLite database: %w", err)
			}
			db.SetMaxOpenConns(1)
			if err = migrate(ctx, db); err != nil {
				return errors.Join(fmt.Errorf("migrate database: %w", err), db.Close())
			}
			users.db = db
			return nil
		},
		OnStop: func(context.Context) error {
			if err := users.db.Close(); err != nil {
				return fmt.Errorf("close SQLite database: %w", err)
			}
			return nil
		},
	})
	return users, nil
}
