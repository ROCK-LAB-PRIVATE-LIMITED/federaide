package tools

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

func isAttachmentMedia(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".pdf" || ampersandImageExts[ext] || videoEnabled() && isTimedMedia(path)
}

const pathPasteOpen = "<!-- FEDLITE_PATH_PASTE -->"
const pathPasteClose = "<!-- /FEDLITE_PATH_PASTE -->"

// WrapMediaPathPaste marks clipboard text with a line that looks like a
// local media path. Other lines stay literal when the paste is expanded.
func WrapMediaPathPaste(text string) (string, bool) {
	if strings.Contains(text, "<!--") {
		return "", false
	}
	for _, line := range strings.Split(text, "\n") {
		if pastedMediaPath(line) != "" {
			return pathPasteOpen + text + pathPasteClose, true
		}
	}
	return "", false
}

func HasPromptReferences(text string) bool {
	return strings.Contains(text, "&") || strings.Contains(text, pathPasteOpen) ||
		videoEnabled() && (len(promptMediaURLs(text)) > 0 || hasPlainTimedPath(text))
}

func unquoteMediaPath(path string) string {
	if len(path) > 1 && (path[0] == '"' || path[0] == '\'') && path[len(path)-1] == path[0] {
		return path[1 : len(path)-1]
	}
	return path
}

func pastedMediaPath(line string) string {
	path := strings.ReplaceAll(unquoteMediaPath(strings.TrimSpace(line)), `\ `, " ")
	if strings.HasPrefix(path, "file:") {
		u, err := url.Parse(path)
		if err != nil || u.Opaque != "" || u.User != nil || (u.Host != "" && u.Host != "localhost") || u.RawQuery != "" || u.Fragment != "" {
			return ""
		}
		path = filepath.FromSlash(u.Path)
		if filepath.VolumeName(path) == "" && strings.HasPrefix(path, string(filepath.Separator)) &&
			filepath.VolumeName(path[1:]) != "" {
			path = path[1:]
		}
	}
	if path == "" || strings.Contains(path, "://") || strings.ContainsAny(path, "\x00\r\n") || !isAttachmentMedia(path) {
		return ""
	}
	return path
}

func renderPathPaste(ctx context.Context, workspace, text string, remaining *int, logFn func(string)) (string, string) {
	var prompt, display strings.Builder
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			prompt.WriteByte('\n')
			display.WriteByte('\n')
		}
		if ctx != nil && ctx.Err() != nil {
			return text, text
		}
		path := strings.TrimPrefix(pastedMediaPath(line), "&")
		if path != "" {
			if resolved, ok := workspaceMediaPath(workspace, path); ok {
				if attachment, ok := renderPromptMedia(ctx, resolved, strings.TrimSpace(line), remaining, logFn); ok {
					prompt.WriteString(attachment)
					display.WriteString(mediaPasteLabel(resolved))
					continue
				} else if isTimedMedia(resolved) && attachment != "" {
					prompt.WriteString(line)
					prompt.WriteString(attachment)
					display.WriteString(line)
					continue
				}
			}
		}
		prompt.WriteString(line)
		display.WriteString(line)
	}
	return prompt.String(), display.String()
}

func workspaceMediaPath(workspace, path string) (string, bool) {
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		path = config.ExpandPath(path)
	}
	absolute, _, err := GetSafePath(workspace, path)
	if err != nil {
		return "", false
	}
	// Clipboard paths use the same workspace boundary as & references.
	// Resolve symlinks before opening a file inferred from pasted text.
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", false
	}
	if _, _, err := GetSafePath(root, resolved); err != nil {
		return "", false
	}
	info, err := os.Stat(resolved)
	return absolute, err == nil && info.Mode().IsRegular()
}

// renderPromptMedia is shared by typed & references and browser forwarding.
func renderPromptMedia(ctx context.Context, path, name string, remaining *int, logFn func(string)) (string, bool) {
	if videoEnabled() && isTimedMedia(path) {
		return renderTimedInput(ctx, path, name, logFn)
	}
	if content, ok := spacedGIFAttachment(ctx, path); ok {
		return content, true
	}
	lowMem := lowMemoryPDF.Load()
	if lowMem && *remaining <= 0 {
		message := i18n.Tf("attachment_limit_reached", "Attachment limit reached: %s", name)
		if logFn != nil {
			logFn(i18n.Tf("log_attachment_warning", "Attachment warning: %s", message))
		}
		return "[" + message + "]", false
	}
	request := pdfPageRange{}
	if lowMem {
		request.maxCount = *remaining
	}
	pdf := strings.EqualFold(filepath.Ext(path), ".pdf")
	var result renderedPDF
	var err error
	if pdf {
		if logFn != nil {
			logFn(i18n.Tf("log_rendering_pdf", "Rendering PDF '%s' to PNG...", name))
		}
		result, err = renderPDFToPNGs(ctx, path, 0, request, func(page, total int) {
			if logFn != nil && total > 1 && (page == 1 || page%5 == 0 || page == total) {
				logFn(i18n.Tf("log_rendering_pdf_page", "Rendering PDF '%s': page %d/%d...", name, page, total))
			}
		})
	} else {
		if logFn != nil {
			logFn(i18n.Tf("log_converting_image", "Converting image '%s' to PNG...", name))
		}
		request.defaultCount = 20
		result, err = renderImageToPNGs(ctx, path, request)
	}
	if err != nil {
		if logFn != nil {
			message := i18n.Tf("log_attachment_failed", "Failed to attach %s: %v", name, err)
			logFn(i18n.Tf("log_attachment_warning", "Attachment warning: %s", message))
		}
		message := strings.NewReplacer("[Attached Image:", "(Attached Image:", "[ImageBase64:", "(ImageBase64:").Replace(err.Error())
		return i18n.Tf("unable_to_attach_file", "[Unable to attach %s: %s]", name, message), false
	}
	if pdf && logFn != nil {
		logFn(i18n.Tf("log_attached_pdf", "Attached PDF '%s' (%d of %d pages rendered as PNG)", name, len(result.paths), result.total))
	}
	*remaining -= len(result.paths)
	var out strings.Builder
	for _, frame := range result.paths {
		fmt.Fprintf(&out, "\n[Attached Image: %s]\n", frame)
	}
	if len(result.paths) < result.total {
		if pdf {
			fmt.Fprintf(&out, "(Attached the first %d of %d pages. Use read on %q to inspect later pages.)", len(result.paths), result.total, name)
		} else {
			fmt.Fprintf(&out, "(Attached the first %d of %d GIF frames. Use read on %q with start_page=%d for more frames.)", len(result.paths), result.total, name, len(result.paths)+1)
		}
	}
	return out.String(), len(result.paths) > 0
}

func mediaPasteLabel(path string) string {
	if isTimedMedia(path) {
		return i18n.T("video_pasted_label", "[media attached]")
	}
	return i18n.T("image_pasted_label", "[image pasted]")
}
