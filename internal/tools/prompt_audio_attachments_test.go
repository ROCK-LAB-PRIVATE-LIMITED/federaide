package tools_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/fedvoice"
	"github.com/rock-lab/fedlite/internal/tools"
	"github.com/rock-lab/fedlite/internal/video"
)

func TestAudioAttachmentPreservesPromptAndAddsTranscript(t *testing.T) {
	if !video.Available {
		t.Skip("media disabled on this architecture")
	}
	workspace := t.TempDir()
	t.Setenv("HOME", workspace)
	if err := os.WriteFile(filepath.Join(workspace, "interview.wav"), fedvoice.WAV(make([]byte, 3200)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithVideoInput(t.Context(), func(context.Context, []byte) (string, error) {
		return "Recorded words", nil
	})
	prompt, display := tools.ExpandPromptWithDisplay(ctx, workspace, "Summarize this &interview.wav", nil)
	if !strings.Contains(prompt, "Summarize this") || !strings.Contains(prompt, "Recorded words") ||
		strings.Contains(display, "Recorded words") || !strings.Contains(display, "[media attached]") {
		t.Fatalf("unexpected prompt %q / display %q", prompt, display)
	}
	toolResult := tools.ReadPath(ctx, workspace, "interview.wav", 0, 0, 0, 0, nil)
	if !strings.Contains(toolResult, "Recorded words") {
		t.Fatalf("read did not use dictation: %q", toolResult)
	}
}
