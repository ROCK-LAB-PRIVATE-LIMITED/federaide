package tools_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/tools"
	"github.com/rock-lab/fedlite/internal/video"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

func TestAudioAttachmentPreservesPromptAndAddsTranscript(t *testing.T) {
	if !video.Available {
		t.Skip("media disabled on this architecture")
	}
	workspace := t.TempDir()
	t.Setenv("HOME", workspace)
	if err := os.WriteFile(filepath.Join(workspace, "interview.wav"), voxfederaide.WAV(make([]byte, 3200)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithVideoInput(t.Context(), func(context.Context, []byte) (string, error) {
		return "Recorded words", nil
	})
	prompt, display := tools.ExpandPromptWithDisplay(ctx, workspace, "Summarize this &interview.wav", nil)
	if !strings.Contains(prompt, "Summarize this") || !strings.Contains(prompt, "Recorded words") ||
		!strings.Contains(prompt, "audio-waterfall.png") ||
		strings.Contains(display, "Recorded words") || !strings.Contains(display, "[media attached]") {
		t.Fatalf("unexpected prompt %q / display %q", prompt, display)
	}
	toolResult := tools.ReadPath(ctx, workspace, "interview.wav", 0, 0, 0, 0, nil)
	if !strings.Contains(toolResult, "Recorded words") {
		t.Fatalf("read did not use dictation: %q", toolResult)
	}
	withoutDictation, _ := tools.ExpandPromptWithDisplay(t.Context(), workspace, "Describe &interview.wav", nil)
	if !strings.Contains(withoutDictation, "audio-waterfall.png") {
		t.Fatalf("prompt without dictation did not attach the spectrum: %q", withoutDictation)
	}
}

func TestReadVideoShowsTranscriptOrReasonAndKeepsPNGFrames(t *testing.T) {
	if !video.Available {
		t.Skip("media disabled on this architecture")
	}
	workspace := t.TempDir()
	t.Setenv("HOME", workspace)
	fixture, err := os.ReadFile(filepath.Join("..", "..", "tests", "testdata", "video", "tone.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "tone.mp4"), fixture, 0600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, text, want string
		err              error
	}{
		{"success", "Spoken text", "Spoken text", nil},
		{"failure", "", "Audio transcription failed:", errors.New("provider refused audio")},
		{"empty", " ", "The dictation provider returned no transcript.", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tools.WithVideoInput(t.Context(), func(context.Context, []byte) (string, error) {
				return tc.text, tc.err
			})
			var logs []string
			result := tools.ReadPath(ctx, workspace, "tone.mp4", 0, 0, 0, 0, func(line string) { logs = append(logs, line) })
			audio, frame := strings.Index(result, tc.want), strings.Index(result, "[Attached Image:")
			if !tools.IsTimedMediaResult(result) || audio < 0 || frame < 0 || audio > frame ||
				!strings.Contains(result, "audio-waterfall.png") || strings.Count(result, "[Attached Image:") < 2 {
				t.Fatalf("result needs audio status or transcript above the frames: %s", result)
			}
			message := llm.Message{Role: llm.RoleTool, Name: "read", Content: result}
			client := &llm.Client{}
			prepared := client.PreprocessMessages(t.Context(), []llm.Message{message}, true, workspace)
			if len(prepared) != 2 || !strings.Contains(prepared[0].Content, tc.want) || len(prepared[1].Parts) == 0 {
				t.Fatal("model did not receive the audio result and sampled images")
			}
			if !strings.Contains(strings.Join(logs, "\n"), "Calculating audio FFT waterfall") {
				t.Fatal("waterfall preparation did not report progress")
			}
			if tc.err != nil && (!strings.Contains(result, tc.err.Error()) || !strings.Contains(strings.Join(logs, "\n"), tc.err.Error())) {
				t.Fatalf("provider error missing from the result or log: %s / %v", result, logs)
			}
		})
	}
}
