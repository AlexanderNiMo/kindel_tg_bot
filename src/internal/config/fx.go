package config

import "go.uber.org/fx"

func Module(cfg Config, err error) fx.Option {
	return fx.Module("config", fx.Provide(func() (Config, error) {
		return cfg, err
	}))
}
