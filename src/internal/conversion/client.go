package conversion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/diagnostic"
	"kindell_send_tg_bot/src/internal/epub"
)

// ErrInvalidFB2 identifies failures in input validation before any conversion attempt.
var ErrInvalidFB2 = errors.New("invalid FB2")

// Converter writes an EPUB to a new path and stops when ctx is cancelled.
type Converter interface {
	Convert(ctx context.Context, inputPath, outputPath string) error
}

type Client struct {
	logger     *slog.Logger
	settings   config.Conversion
	converters []Converter
}

// Convert publishes the first validated EPUB 3 at outputPath. The caller owns
// the input and final output. Each call stages its attempts in a private directory.
func (c *Client) Convert(ctx context.Context, inputPath, outputPath string) error {
	inputPath, err := filepath.Abs(inputPath)
	if err != nil {
		return fmt.Errorf("resolve FB2 input path: %w", err)
	}
	if err := book.ValidateFB2(ctx, inputPath); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidFB2, err)
	}
	outputPath, err = filepath.Abs(outputPath)
	if err != nil {
		return fmt.Errorf("resolve EPUB output path: %w", err)
	}
	if inputPath == outputPath {
		return errors.New("input and output must use different paths")
	}
	workDir, err := os.MkdirTemp(filepath.Dir(outputPath), ".fb2-convert-*")
	if err != nil {
		return fmt.Errorf("create conversion directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(workDir); err != nil {
			c.logger.ErrorContext(ctx, "Removing conversion directory failed", "error", err)
		}
	}()

	var failures []error
	attempts := c.converters[:min(c.settings.MaxAttempts, len(c.converters))]
	for i, converter := range attempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		staged := filepath.Join(workDir, fmt.Sprintf("attempt-%d.epub", i+1))
		err := c.attempt(ctx, converter, inputPath, staged)
		if ctx.Err() != nil && !errors.Is(err, ctx.Err()) {
			err = errors.Join(err, ctx.Err())
		}

		if err == nil {
			if _, primary := converter.(calibre); primary && c.settings.OnlineMetadata.Enabled {
				enriched := filepath.Join(workDir, "online.epub")
				updated, lookupErr := enrichOnline(ctx, c.settings.OnlineMetadata, inputPath, staged, enriched)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if lookupErr != nil {
					c.logger.WarnContext(ctx, "Online metadata unavailable", "error", lookupErr)
				} else if updated {
					staged = enriched
					c.logger.InfoContext(ctx, "Book enriched with online metadata")
				} else {
					c.logger.DebugContext(ctx, "No matching online metadata to add")
				}
			}
			if err := os.Rename(staged, outputPath); err != nil {
				return fmt.Errorf("publish converted EPUB: %w", err)
			}
			return nil
		}
		failure := fmt.Errorf("attempt %d (%T): %w", i+1, converter, err)
		failures = append(failures, failure)
		if ctx.Err() != nil {
			break
		}
		if i+1 < len(attempts) {
			c.logger.WarnContext(ctx, "Retrying FB2 conversion with fallback", "attempt", i+1, "error", failure)
		}
	}
	return fmt.Errorf("FB2 conversion failed: %w", errors.Join(failures...))
}

func (c *Client) attempt(parent context.Context, converter Converter, input, output string) (err error) {
	ctx, cancel := context.WithTimeout(parent, c.settings.AttemptTimeout)
	defer cancel()
	err = converter.Convert(ctx, input, output)
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	if err != nil {
		return err
	}
	if err := validateConverted(output); err != nil {
		return err
	}
	return ctx.Err()
}

func validateConverted(output string) (err error) {
	f, err := os.Open(output)
	if err != nil {
		return err
	}
	defer diagnostic.Close(f, "close converted EPUB", &err)
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := epub.Validate3(f, info.Size()); err != nil {
		return fmt.Errorf("validate converted EPUB: %w", err)
	}
	return nil
}
