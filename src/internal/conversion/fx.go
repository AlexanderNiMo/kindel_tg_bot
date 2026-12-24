package conversion

import (
	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/config"
)

var Module = fx.Module("conversion", fx.Supply(fbc{}), fx.Provide(newClient))

func newClient(cfg config.Config, primary fbc) *Client {
	return &Client{
		settings:   cfg.Conversion,
		converters: []Converter{primary},
	}
}
