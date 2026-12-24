package main

import (
	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/auth"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/conversion"
	"kindell_send_tg_bot/src/internal/logging"
	"kindell_send_tg_bot/src/internal/mailer"
	"kindell_send_tg_bot/src/internal/storage"
	"kindell_send_tg_bot/src/internal/telegram"
)

func newApp(configPath string) *fx.App {
	return fx.New(
		config.Module(configPath),
		logging.Module,
		auth.Module,
		storage.Module,
		mailer.Module,
		conversion.Module,
		telegram.Module,
	)
}
