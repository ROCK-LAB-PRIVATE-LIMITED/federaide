package tui

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestVoiceParagraphsSynthesizeWhilePreviousAudioPlays(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	queue := newVoiceParagraphQueue()
	queue.push([]string{"first"}, false)
	firstPlaying := make(chan struct{})
	secondSynthesized := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- playVoiceParagraphs(ctx, queue, func(_ context.Context, text string) ([]byte, error) {
			if text == "second" {
				close(secondSynthesized)
			}
			return []byte(text), nil
		}, func(audio io.Reader) error {
			data, err := io.ReadAll(audio)
			if err == nil && string(data) == "first" {
				close(firstPlaying)
				select {
				case <-secondSynthesized:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return err
		}, func(bool) {})
	}()
	select {
	case <-firstPlaying:
	case <-ctx.Done():
		t.Fatal("first paragraph waited for stream completion")
	}
	queue.push([]string{"second"}, true)
	if err := <-done; err != nil {
		t.Fatalf("second paragraph did not synthesize during playback: %v", err)
	}
}
