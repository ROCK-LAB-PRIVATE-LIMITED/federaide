package video

import "testing"

func TestMediaURLsAndFrameCounts(t *testing.T) {
	for _, good := range []string{
		"https://youtu.be/jNQXAC9IVRw", "https://www.youtube.com/watch?v=jNQXAC9IVRw&t=4",
		"https://example.org/stream.webm?q=1", "https://example.org/track.flac",
	} {
		if !IsURL(good) {
			t.Errorf("did not recognize %s", good)
		}
	}
	for _, bad := range []string{"https://r5.googlevideo.com/videoplayback.mp4", "https://example.org/readme", "https://user@example.org/clip.mov"} {
		if IsURL(bad) {
			t.Errorf("recognized %s as media", bad)
		}
	}
	if n, ok := ParseFrameCount("default"); !ok || n != 10 {
		t.Fatalf("default frame count = %d, %v", n, ok)
	}
	for _, value := range []string{"0", "21", "-1", "9.5"} {
		if _, ok := ParseFrameCount(value); ok {
			t.Errorf("accepted frame count %q", value)
		}
	}
}
