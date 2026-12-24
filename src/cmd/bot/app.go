package main

import (
	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/logging"
	"kindell_send_tg_bot/src/internal/telegram"
)

func newApp(configPath string) *fx.App {
	return fx.New(
		config.Module(configPath),
		logging.Module,
		telegram.Module,
	)
}
