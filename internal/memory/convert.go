package memory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/nlpodyssey/cybertron/pkg/converter"
	"github.com/rock-lab/fedlite/internal/selfupdate"
)

const convertedEmbeddingFile = "spago_model.bin"

func prepareEmbeddingConversion(ctx context.Context, modelDir string) error {
	output := filepath.Join(modelDir, convertedEmbeddingFile)
	if info, err := os.Stat(output); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("invalid converted embedding model at %q", output)
		}
		if info.Size() > 0 {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// Cybertron writes directly to stdout and to its output file. Isolate it
	// from the terminal and publish the new cache file only after it exits.
	staging, err := os.MkdirTemp(modelDir, ".convert-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, name := range []string{"config.json", "vocab.txt", "pytorch_model.bin"} {
		if err := stageEmbeddingInput(ctx, filepath.Join(modelDir, name), filepath.Join(staging, name)); err != nil {
			return err
		}
	}
	executable, err := selfupdate.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, executable, "--convert-embedding-model", staging)
	if _, err := cmd.Output(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if detail := strings.TrimSpace(string(exitErr.Stderr)); detail != "" {
				return fmt.Errorf("embedding conversion: %s", detail)
			}
		}
		return fmt.Errorf("embedding conversion worker: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(filepath.Join(staging, convertedEmbeddingFile), output)
}

func stageEmbeddingInput(ctx context.Context, source, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if os.Link(source, destination) == nil {
		return nil
	}
	// Some filesystems used for a model cache do not support hard links.
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.Create(destination)
	if err != nil {
		return err
	}
	defer output.Close()

	buf := make([]byte, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := input.Read(buf)
		if n > 0 {
			if _, writeErr := output.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
		}
		if err == io.EOF {
			return output.Close()
		}
		if err != nil {
			return err
		}
	}
}

// RunEmbeddingConversionWorker is called by the CLI before starting the TUI.
func RunEmbeddingConversionWorker(args []string) int {
	if len(args) != 1 || localEmbeddingsDisabled.Load() {
		return 2
	}
	if err := converter.Convert[float32](args[0], false); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
