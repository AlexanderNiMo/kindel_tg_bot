package conversion

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/epub"
)

// ErrInvalidFB2 identifies failures in input validation before any conversion attempt.
var ErrInvalidFB2 = errors.New("invalid FB2")

// Converter writes an EPUB to a new path and stops when ctx is cancelled.
type Converter interface {
	Convert(ctx context.Context, inputPath, outputPath string) error
}

type Client struct {
	settings   config.Conversion
	converters []Converter
}

// Convert publishes the first validated EPUB 3 at outputPath. The caller owns
// the input and final output. Each call stages its attempts in a private directory.
func (c *Client) Convert(ctx context.Context, inputPath, outputPath string) error {
	inputPath, err := filepath.Abs(inputPath)
	if err != nil {
		return err
	}
	if err := book.ValidateFB2(ctx, inputPath); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidFB2, err)
	}
	outputPath, err = filepath.Abs(outputPath)
	if err != nil {
		return err
	}
	if inputPath == outputPath {
		return errors.New("input and output must use different paths")
	}
	workDir, err := os.MkdirTemp(filepath.Dir(outputPath), ".fb2-convert-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	var failures []error
	for i, converter := range c.converters[:min(c.settings.MaxAttempts, len(c.converters))] {
		if err := ctx.Err(); err != nil {
			return err
		}
		staged := filepath.Join(workDir, fmt.Sprintf("attempt-%d.epub", i+1))
		err := c.attempt(ctx, converter, inputPath, staged)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			return os.Rename(staged, outputPath)
		}
		failures = append(failures, fmt.Errorf("attempt %d: %w", i+1, err))
	}
	return fmt.Errorf("FB2 conversion failed: %w", errors.Join(failures...))
}

func (c *Client) attempt(parent context.Context, converter Converter, input, output string) error {
	ctx, cancel := context.WithTimeout(parent, c.settings.AttemptTimeout)
	defer cancel()
	err := converter.Convert(ctx, input, output)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	f, err := os.Open(output)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := epub.Validate3(f, info.Size()); err != nil {
		return fmt.Errorf("validate converted EPUB: %w", err)
	}
	return ctx.Err()
}
