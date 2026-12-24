package storage

import (
	"context"
	"database/sql"
)

type Users struct{ db *sql.DB }

func (s *Users) Registered(ctx context.Context, id int64) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE telegram_id = ?)", id).Scan(&exists)
	return exists, err
}

func (s *Users) Register(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO users (telegram_id) VALUES (?) ON CONFLICT(telegram_id) DO NOTHING", id)
	return err
}

func (s *Users) SetKindleEmail(ctx context.Context, id int64, email string) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE users SET settings = jsonb_set(settings, '$.kindle_email', ?)
		WHERE telegram_id = ?`, email, id)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err == nil && updated == 0 {
		return sql.ErrNoRows
	}
	return err
}

// KindleEmail returns an empty address for registered users awaiting setup,
// and sql.ErrNoRows for users who have not registered.
func (s *Users) KindleEmail(ctx context.Context, id int64) (string, error) {
	var email string
	err := s.db.QueryRowContext(ctx, `
		SELECT coalesce(json_extract(settings, '$.kindle_email'), '')
		FROM users WHERE telegram_id = ?`, id).Scan(&email)
	return email, err
}
