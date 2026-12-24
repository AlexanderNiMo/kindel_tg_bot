package logging

import (
	"log/slog"
	"os"

	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/config"
)

var Module = fx.Module("logging", fx.Provide(newLogger))

func newLogger(cfg config.Config) *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.Log.Level}))
}
