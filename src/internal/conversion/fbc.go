package conversion

import (
	"context"
	"os/exec"
)

type fbc struct{}

func (fbc) Convert(ctx context.Context, inputPath, outputPath string) error {
	return exec.CommandContext(ctx, "fbc", "convert", "--to", "epub3", "-o", outputPath, inputPath).Run()
}
