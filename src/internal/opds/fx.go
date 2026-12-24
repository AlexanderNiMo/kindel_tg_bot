package opds

import "go.uber.org/fx"

var Module = fx.Module("opds", fx.Provide(newClient))
