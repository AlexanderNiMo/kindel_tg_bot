package config

import "go.uber.org/fx"

func Module(path string) fx.Option {
	return fx.Module("config", fx.Provide(func() (Config, error) {
		return Load(path)
	}))
}
