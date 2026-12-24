package conversion

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
)

type fbc struct{}

func (fbc) Convert(ctx context.Context, inputPath, outputPath string) error {
	cmd := exec.CommandContext(ctx, "fbc", "convert", "--to", "epub3", "-o", outputPath, inputPath)
	// fbc creates a log in its working directory or, as a fallback, in TMPDIR.
	cmd.Dir = filepath.Dir(outputPath)
	cmd.Env = append(cmd.Environ(), "TMPDIR="+cmd.Dir)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run fbc convert: %w", err)
	}
	return nil
}
