package tests

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/tools"
)

var attachedPNG = regexp.MustCompile(`\[Attached Image: ([^\]]+\.png)\]`)

func TestReadAndAmpersandNormalizeStillImages(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	heic, err := os.ReadFile("testdata/attachment.heic")
	if err != nil {
		t.Fatal(err)
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 1)), nil); err != nil {
		t.Fatal(err)
	}
	// A 24-bit BMP with one padded row containing a single red pixel.
	bmp := []byte{
		'B', 'M', 58, 0, 0, 0, 0, 0, 0, 0, 54, 0, 0, 0,
		40, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 24, 0,
		0, 0, 0, 0, 4, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0, 255, 0,
	}
	for _, tc := range []struct {
		name string
		data []byte
		size image.Point
	}{
		{"photo.HEIC", heic, image.Pt(96, 64)},
		{"photo.jpg", jpg.Bytes(), image.Pt(2, 1)},
		{"photo.bmp", bmp, image.Pt(1, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, tc.name), tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			read := tools.ReadPath(t.Context(), dir, tc.name, 0, 0, 0, 0, nil)
			prompt := tools.ExpandAmpersandRefsContext(t.Context(), dir, "inspect &"+tc.name, nil)
			for _, output := range []string{read, prompt} {
				images := attachedPNG.FindAllStringSubmatch(output, -1)
				if len(images) != 1 {
					t.Fatalf("expected one PNG: %s", output)
				}
				img := openAttachmentPNG(t, images[0][1])
				if img.Bounds().Size() != tc.size {
					t.Fatalf("size = %v, want %v", img.Bounds().Size(), tc.size)
				}
			}
		})
	}
}

func TestGIFFilesAttachCompositedFrames(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	red := color.NRGBA{R: 255, A: 255}
	blue := color.NRGBA{B: 255, A: 255}
	green := color.NRGBA{G: 255, A: 255}
	palette := color.Palette{color.Transparent, red, blue, green}
	frame := func(rect image.Rectangle, idx uint8) *image.Paletted {
		img := image.NewPaletted(rect, palette)
		img.SetColorIndex(rect.Min.X, rect.Min.Y, idx)
		return img
	}
	animation := &gif.GIF{
		Image: []*image.Paletted{
			frame(image.Rect(0, 0, 3, 1), 1),
			frame(image.Rect(0, 0, 1, 1), 2),
			frame(image.Rect(1, 0, 2, 1), 3),
			frame(image.Rect(2, 0, 3, 1), 2),
		},
		Delay:    []int{10, 10, 10, 10},
		Disposal: []byte{gif.DisposalNone, gif.DisposalPrevious, gif.DisposalBackground, gif.DisposalNone},
	}
	var data bytes.Buffer
	if err := gif.EncodeAll(&data, animation); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "animation.gif"), data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	read := tools.ReadPath(t.Context(), dir, "animation.gif", 0, 0, 3, 4, nil)
	selected := attachedPNG.FindAllStringSubmatch(read, -1)
	if len(selected) != 2 || !strings.Contains(read, "frames 3-4 of 4") {
		t.Fatalf("unexpected frame range: %s", read)
	}
	third := openAttachmentPNG(t, selected[0][1])
	if color.NRGBAModel.Convert(third.At(0, 0)) != red || color.NRGBAModel.Convert(third.At(1, 0)) != green {
		t.Fatal("frame 3 did not restore the canvas after frame 2")
	}
	fourth := openAttachmentPNG(t, selected[1][1])
	if _, _, _, alpha := fourth.At(1, 0).RGBA(); alpha != 0 || color.NRGBAModel.Convert(fourth.At(2, 0)) != blue {
		t.Fatal("frame 4 did not clear the disposed region")
	}
	prompt := tools.ExpandAmpersandRefsContext(t.Context(), dir, "inspect &animation.gif", nil)
	if images := attachedPNG.FindAllStringSubmatch(prompt, -1); len(images) != 4 {
		t.Fatalf("expected four frames in %s", prompt)
	}
}

func TestVisionMessagesSendJPEGVariantsAsPNG(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	var baseline, grayscale bytes.Buffer
	if err := jpeg.Encode(&baseline, image.NewRGBA(image.Rect(0, 0, 4, 2)), nil); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&grayscale, image.NewGray(image.Rect(0, 0, 6, 3)), nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		fixture string
		data    []byte
		size    image.Point
	}{
		{name: "baseline.jpg", data: baseline.Bytes(), size: image.Pt(4, 2)},
		{name: "grayscale.JPEG", data: grayscale.Bytes(), size: image.Pt(6, 3)},
		{name: "progressive.jpeg", fixture: "progressive.jpeg", size: image.Pt(24, 16)},
		{name: "cmyk.jpg", fixture: "cmyk.jpg", size: image.Pt(24, 16)},
		{name: "camera.jpg", fixture: "exif-rotated.jpg", size: image.Pt(16, 24)},
		{name: "clipboard.jfif", data: baseline.Bytes(), size: image.Pt(4, 2)},
		{name: "photo.jpe", data: baseline.Bytes(), size: image.Pt(4, 2)},
		{name: "photo.jif", data: baseline.Bytes(), size: image.Pt(4, 2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.data
			if tc.fixture != "" {
				var err error
				data, err = os.ReadFile(filepath.Join("testdata", tc.fixture))
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, tc.name), data, 0o600); err != nil {
				t.Fatal(err)
			}
			inline := fmt.Sprintf("[ImageBase64: data:image/jpeg;base64,%s]", base64.StdEncoding.EncodeToString(data))
			prompt := tools.ExpandAmpersandRefsContext(t.Context(), dir, "Inspect &"+tc.name, nil)
			read := tools.ReadPath(t.Context(), dir, tc.name, 0, 0, 0, 0, nil)
			client := llm.NewClient(nil, nil)
			for _, input := range []struct {
				name string
				msg  llm.Message
			}{
				{"mobile prompt", llm.Message{Role: llm.RoleUser, Content: prompt}},
				{"read result", llm.Message{Role: llm.RoleTool, Content: read, Name: "read"}},
				{"inline paste", llm.Message{Role: llm.RoleUser, Content: inline}},
				{"older chat path", llm.Message{Role: llm.RoleUser, Content: "[Attached Image: " + tc.name + "]"}},
			} {
				t.Run(input.name, func(t *testing.T) {
					msgs := client.PreprocessMessages(t.Context(), []llm.Message{input.msg}, true, dir)
					count := 0
					for _, msg := range msgs {
						for _, part := range msg.Parts {
							if part.Type != "image_url" {
								continue
							}
							count++
							raw, ok := strings.CutPrefix(part.ImageURL.URL, "data:image/png;base64,")
							if !ok {
								t.Fatal("attachment was sent with a non-PNG MIME type")
							}
							decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(raw))
							img, err := png.Decode(decoder)
							if err != nil {
								t.Fatal(err)
							}
							if img.Bounds().Size() != tc.size {
								t.Fatalf("PNG size = %v, want %v", img.Bounds().Size(), tc.size)
							}
							if tc.fixture == "exif-rotated.jpg" {
								r, _, b, _ := img.At(img.Bounds().Dx()-1, 0).RGBA()
								if r <= b {
									t.Fatal("expected the original red top edge on the right after clockwise rotation")
								}
							}
						}
					}
					if count != 1 {
						t.Fatalf("got %d PNGs, want 1", count)
					}
				})
			}
		})
	}
}

func TestAttachmentFailuresStayVisibleToTheModel(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	for _, filename := range []string{"broken.jpg", "broken.pdf"} {
		if err := os.WriteFile(filepath.Join(dir, filename), []byte("invalid file contents"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := tools.ExpandAmpersandRefsContext(t.Context(), dir, "Inspect &"+filename, nil)
		if !strings.Contains(got, "[Unable to attach "+filename+": ") {
			t.Fatalf("expected an explicit failure for %s, got %q", filename, got)
		}
	}

	client := llm.NewClient(nil, nil)
	literal := llm.ForwardedFileTextStart + "[Attached Image: example.png]<!-- /FEDLITE_PASTE -->"
	for _, tag := range []string{"[Attached Image: cached-page.png]", "[ImageBase64: data:image/jpeg;base64,AAAA]"} {
		msgs := client.PreprocessMessages(t.Context(), []llm.Message{{Role: llm.RoleUser, Content: "Inspect " + tag + literal}}, false, dir)
		if len(msgs[0].Parts) != 0 || !strings.Contains(msgs[0].Content, "vision is disabled") ||
			strings.Contains(msgs[0].Content, tag) || !strings.HasSuffix(msgs[0].Content, literal) {
			t.Fatalf("expected a visible image limitation and literal file text, got %+v", msgs[0])
		}
	}
}

func openAttachmentPNG(t *testing.T, path string) image.Image {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestPromptMediaPathsKeepOriginalTextOnFailure(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	photo, err := os.ReadFile("testdata/progressive.jpeg")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"screenshot.JPG": photo, "with spaces.jpeg": photo, "broken.png": []byte("bad image")} {
		if err := os.WriteFile(filepath.Join(workspace, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pdf := tools.RenderMarkdownToPDF(t.Context(), workspace, "# Pasted report", "", "report.pdf", "", nil, nil)
	if !strings.Contains(pdf, "1 page") {
		t.Fatal(pdf)
	}
	pasted := "\"with spaces.jpeg\"\nbroken.png\nmissing.webp\nnotes.txt\nreport.pdf"
	wrapped, ok := tools.WrapMediaPathPaste(pasted)
	if !ok {
		t.Fatal("expected a list of local media paths")
	}
	prompt := "Inspect &\"with spaces.jpeg\", &screenshot.JPG and &broken.png\n" + wrapped
	expanded, display := tools.ExpandPromptWithDisplay(t.Context(), workspace, prompt, nil)
	wantDisplay := "Inspect [image pasted], [image pasted] and &broken.png\n[image pasted]\nbroken.png\nmissing.webp\nnotes.txt\n[image pasted]"
	if display != wantDisplay {
		t.Fatalf("display = %q, want %q", display, wantDisplay)
	}
	if !strings.Contains(expanded, "&broken.png") || !strings.Contains(expanded, "\nbroken.png\nmissing.webp\nnotes.txt\n") {
		t.Fatalf("failed paths were lost from the prompt: %q", expanded)
	}
	client := llm.NewClient(nil, nil)
	messages := client.PreprocessMessages(t.Context(), []llm.Message{{Role: llm.RoleUser, Content: expanded}}, true, workspace)
	images := 0
	for _, part := range messages[0].Parts {
		if part.Type == "image_url" {
			images++
			if !strings.HasPrefix(part.ImageURL.URL, "data:image/png;base64,") {
				t.Fatal("expected a base64 PNG in the model request")
			}
		}
	}
	if images != 4 {
		t.Fatalf("got %d encoded images, want 4", images)
	}

	outside := filepath.Join(home, "outside.jpeg")
	if err := os.WriteFile(outside, photo, 0o600); err != nil {
		t.Fatal(err)
	}
	wrapped, ok = tools.WrapMediaPathPaste(outside)
	if !ok {
		t.Fatal("expected an absolute path to be considered for conversion")
	}
	got, display := tools.ExpandPromptWithDisplay(t.Context(), workspace, wrapped, nil)
	if got != outside || display != outside {
		t.Fatalf("path outside the workspace was changed: %q, %q", got, display)
	}
	for _, text := range []string{"a sentence about a photo", "https://example.org/photo.jpg", "notes.txt"} {
		if _, ok := tools.WrapMediaPathPaste(text); ok {
			t.Fatalf("ordinary pasted text or URL was detected as a local media path: %q", text)
		}
	}
}
