package main

import (
	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/auth"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/conversion"
	"kindell_send_tg_bot/src/internal/logging"
	"kindell_send_tg_bot/src/internal/mailer"
	"kindell_send_tg_bot/src/internal/opds"
	"kindell_send_tg_bot/src/internal/storage"
	"kindell_send_tg_bot/src/internal/telegram"
)

func appOptions(configPath string) fx.Option {
	cfg, err := config.Load(configPath)
	return fx.Options(
		config.Module(cfg, err),
		logging.Module(cfg.Log.Level),
		auth.Module,
		storage.Module,
		mailer.Module,
		opds.Module,
		conversion.Module,
		telegram.Module,
	)
}
