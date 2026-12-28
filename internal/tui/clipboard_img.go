/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
)

func clipboardTextCommand(ctx context.Context) *exec.Cmd {
	switch runtime.GOOS {
	case "darwin":
		return exec.CommandContext(ctx, "pbcopy")
	case "windows":
		return exec.CommandContext(ctx, "clip")
	default:
		for _, binary := range []struct {
			name string
			args []string
		}{
			{"termux-clipboard-set", nil},
			{"wl-copy", nil},
			{"xclip", []string{"-selection", "clipboard"}},
			{"xsel", []string{"--clipboard", "--input"}},
		} {
			if path, err := exec.LookPath(binary.name); err == nil {
				return exec.CommandContext(ctx, path, binary.args...)
			}
		}
	}
	return nil
}

func copyTextToClipboard(ctx context.Context, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if cmd := clipboardTextCommand(ctx); cmd != nil {
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if term.IsTerminal(os.Stdout.Fd()) {
		encoded := base64.StdEncoding.EncodeToString([]byte(text))
		_, err := fmt.Fprintf(os.Stdout, "\x1b]52;c;%s\a", encoded)
		return err
	}
	return errors.New(uiText("no_clipboard_available"))
}

func readClipboardImage() (mimeType string, data []byte, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	switch runtime.GOOS {
	case "darwin":
		return readDarwinClipboardImage(ctx)
	case "windows":
		return readWindowsClipboardImage(ctx)
	default:
		return readUnixClipboardImage(ctx)
	}
}

func readDarwinClipboardImage(ctx context.Context) (string, []byte, bool) {
	tmpDir, err := os.MkdirTemp("", "federaide-clip-")
	if err != nil {
		return "", nil, false
	}
	defer os.RemoveAll(tmpDir)

	pngPath := filepath.Join(tmpDir, "clip.png")
	if _, err := exec.LookPath("pngpaste"); err == nil {
		cmd := exec.CommandContext(ctx, "pngpaste", pngPath)
		if cmd.Run() == nil {
			if b, rErr := os.ReadFile(pngPath); rErr == nil && len(b) > 0 {
				return "image/png", b, true
			}
		}
	}

	tiffPath := filepath.Join(tmpDir, "clip.tiff")
	script := `
try
	set d to the clipboard as «class PNGf»
	set f to open for access POSIX file "` + pngPath + `" with write permission
	write d to f
	close access f
	return "png"
on error
	try
		set d to the clipboard as TIFF picture
		set f to open for access POSIX file "` + tiffPath + `" with write permission
		write d to f
		close access f
		return "tiff"
	on error
		return ""
	end try
end try`
	out, err := exec.CommandContext(ctx, "osascript", "-e", script).Output()
	if err != nil {
		return "", nil, false
	}
	kind := strings.TrimSpace(string(out))
	if kind == "png" {
		if b, rErr := os.ReadFile(pngPath); rErr == nil && len(b) > 0 {
			return "image/png", b, true
		}
	}
	if kind == "tiff" {
		if _, sErr := exec.LookPath("sips"); sErr == nil {
			if exec.CommandContext(ctx, "sips", "-s", "format", "png", tiffPath, "--out", pngPath).Run() == nil {
				if b, rErr := os.ReadFile(pngPath); rErr == nil && len(b) > 0 {
					return "image/png", b, true
				}
			}
		}
	}
	return "", nil, false
}

func readWindowsClipboardImage(ctx context.Context) (string, []byte, bool) {
	ps := `Add-Type -AssemblyName System.Windows.Forms; if ([System.Windows.Forms.Clipboard]::ContainsImage()) { $i = [System.Windows.Forms.Clipboard]::GetImage(); $m = New-Object System.IO.MemoryStream; $i.Save($m, [System.Drawing.Imaging.ImageFormat]::Png); [Convert]::ToBase64String($m.ToArray()) }`
	out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", ps).Output()
	if err != nil {
		return "", nil, false
	}
	clean := strings.TrimSpace(string(out))
	if clean == "" {
		return "", nil, false
	}
	decoded, err := base64.StdEncoding.DecodeString(clean)
	if err != nil || len(decoded) == 0 {
		return "", nil, false
	}
	return "image/png", decoded, true
}

func readUnixClipboardImage(ctx context.Context) (string, []byte, bool) {
	cands := []string{"image/png", "image/heic", "image/heif", "image/jpeg", "image/webp", "image/gif", "image/bmp"}
	if _, err := exec.LookPath("wl-paste"); err == nil {
		if typesOut, tErr := exec.CommandContext(ctx, "wl-paste", "--list-types").Output(); tErr == nil {
			typesStr := string(typesOut)
			for _, mt := range cands {
				if strings.Contains(typesStr, mt) {
					if b, rErr := exec.CommandContext(ctx, "wl-paste", "--no-newline", "--type", mt).Output(); rErr == nil && len(b) > 0 {
						return mt, b, true
					}
				}
			}
		}
	}
	if _, err := exec.LookPath("xclip"); err == nil {
		if targetsOut, tErr := exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-t", "TARGETS", "-o").Output(); tErr == nil {
			targetsStr := string(targetsOut)
			for _, mt := range cands {
				if strings.Contains(targetsStr, mt) {
					var outBuf bytes.Buffer
					cmd := exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-t", mt, "-o")
					cmd.Stdout = &outBuf
					if cmd.Run() == nil && outBuf.Len() > 0 {
						return mt, outBuf.Bytes(), true
					}
				}
			}
		}
	}
	return "", nil, false
}
