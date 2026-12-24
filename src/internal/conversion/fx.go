package conversion

import (
	"log/slog"

	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/config"
)

var Module = fx.Module("conversion", fx.Supply(fbc{}, calibre{}), fx.Provide(newClient))

func newClient(cfg config.Config, primary fbc, fallback calibre, logger *slog.Logger) *Client {
	return &Client{
		settings:   cfg.Conversion,
		logger:     logger.With("component", "conversion"),
		converters: []Converter{primary, fallback},
	}
}
