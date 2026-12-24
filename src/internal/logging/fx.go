package logging

import (
	"log/slog"
	"os"

	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"
)

func Module(level slog.Level) fx.Option {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	return fx.Options(
		fx.Module("logging", fx.Supply(logger)),
		fx.WithLogger(func() fxevent.Logger {
			events := &fxevent.SlogLogger{Logger: logger.With("component", "fx")}
			events.UseLogLevel(slog.LevelDebug)
			return events
		}),
	)
}
