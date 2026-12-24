package conversion

import (
	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/config"
)

var Module = fx.Module("conversion", fx.Supply(fbc{}, calibre{}), fx.Provide(newClient))

func newClient(cfg config.Config, primary fbc, fallback calibre) *Client {
	return &Client{
		settings:   cfg.Conversion,
		converters: []Converter{primary, fallback},
	}
}
