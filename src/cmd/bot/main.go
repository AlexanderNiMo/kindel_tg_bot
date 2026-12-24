package main

import (
	"flag"

	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/logging"
	"kindell_send_tg_bot/src/internal/telegram"
)

func main() {
	path := flag.String("config", "config.yaml", "path to YAML configuration")
	flag.Parse()

	fx.New(
		config.Module(*path),
		logging.Module,
		telegram.Module,
	).Run()
}
