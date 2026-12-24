package conversion

import (
	"context"
	"os/exec"
	"path/filepath"
)

type fbc struct{}

func (fbc) Convert(ctx context.Context, inputPath, outputPath string) error {
	cmd := exec.CommandContext(ctx, "fbc", "convert", "--to", "epub3", "-o", outputPath, inputPath)
	// fbc creates a log in its working directory or, as a fallback, in TMPDIR.
	cmd.Dir = filepath.Dir(outputPath)
	cmd.Env = append(cmd.Environ(), "TMPDIR="+cmd.Dir)
	return cmd.Run()
}
