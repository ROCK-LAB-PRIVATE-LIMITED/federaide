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
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/debuglog"
)

var bareURLRe = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `]+`)

func isSafeHTTPURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if u.Host == "" {
		return "", false
	}
	return u.String(), true
}

func trimTrailingURLPunct(raw string) (u string, trail string) {
	u = raw
	for u != "" {
		last := u[len(u)-1]
		switch last {
		case '.', ',', ';', ':', '!', '?', '\'', '"':
			trail = string(last) + trail
			u = u[:len(u)-1]
			continue
		case ')':
			if strings.Count(u, ")") > strings.Count(u, "(") {
				trail = ")" + trail
				u = u[:len(u)-1]
				continue
			}
		case ']':
			if strings.Count(u, "]") > strings.Count(u, "[") {
				trail = "]" + trail
				u = u[:len(u)-1]
				continue
			}
		case '}':
			if strings.Count(u, "}") > strings.Count(u, "{") {
				trail = "}" + trail
				u = u[:len(u)-1]
				continue
			}
		}
		break
	}
	return u, trail
}

// openBrowserURL attempts to open an http/https URL in the default browser using pure Go (no CGO).
// Failures (e.g., on mobile devices or headless terminals) are silently swallowed.
func openBrowserURL(rawURL string) bool {
	safeURL, ok := isSafeHTTPURL(rawURL)
	if !ok {
		return false
	}

	buildCmd := func(target string) *exec.Cmd {
		switch runtime.GOOS {
		case "darwin":
			if _, err := exec.LookPath("open"); err == nil {
				return exec.Command("open", target)
			}
		case "windows":
			return exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
		default:
			for _, bin := range []string{"termux-open-url", "xdg-open", "sensible-browser"} {
				if _, err := exec.LookPath(bin); err == nil {
					return exec.Command(bin, target)
				}
			}
			if _, err := exec.LookPath("gio"); err == nil {
				return exec.Command("gio", "open", target)
			}
		}
		return nil
	}

	cmd := buildCmd(safeURL)
	if cmd == nil {
		return false
	}
	go func(c *exec.Cmd) {
		defer debuglog.RecoverWorker("tui.openBrowser")
		c.Stdin = nil
		c.Stdout = nil
		c.Stderr = nil
		_ = c.Run()
	}(cmd)
	return true
}

func linkifyRenderedText(sty Styles, s string) string {
	locs := bareURLRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	cursor := 0
	for _, loc := range locs {
		b.WriteString(s[cursor:loc[0]])
		u, trail := trimTrailingURLPunct(s[loc[0]:loc[1]])
		if _, ok := isSafeHTTPURL(u); ok {
			b.WriteString(osc8Link(u, sty.LinkStyle.Render(u)))
			b.WriteString(trail)
		} else {
			b.WriteString(s[loc[0]:loc[1]])
		}
		cursor = loc[1]
	}
	b.WriteString(s[cursor:])
	return b.String()
}

func stripAllANSIAndOSC(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			switch s[i+1] {
			case '[':
				j := i + 2
				for j < len(s) {
					c := s[j]
					if c >= 0x40 && c <= 0x7e {
						j++
						break
					}
					j++
				}
				i = j
				continue
			case ']':
				j := i + 2
				for j < len(s) {
					if s[j] == 0x07 {
						j++
						break
					}
					if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func detectClickedURL(lines []string, targetX, targetY int) string {
	if targetY < 0 || targetY >= len(lines) || targetX < 0 {
		return ""
	}

	activeURL := ""
	for row := 0; row <= targetY; row++ {
		line := lines[row]
		col := 0
		for i := 0; i < len(line); {
			if line[i] == 0x1b && i+1 < len(line) {
				if line[i+1] == '[' {
					j := i + 2
					for j < len(line) {
						c := line[j]
						if c >= 0x40 && c <= 0x7e {
							j++
							break
						}
						j++
					}
					i = j
					continue
				}
				if line[i+1] == ']' {
					j := i + 2
					termLen := 0
					for j < len(line) {
						if line[j] == 0x07 {
							termLen = 1
							j++
							break
						}
						if line[j] == 0x1b && j+1 < len(line) && line[j+1] == '\\' {
							termLen = 2
							j += 2
							break
						}
						j++
					}
					seq := line[i:j]
					const osc8Prefix = "\x1b]8;"
					if termLen > 0 && len(seq) >= len(osc8Prefix)+termLen && strings.HasPrefix(seq, osc8Prefix) {
						_, activeURL, _ = strings.Cut(seq[len(osc8Prefix):len(seq)-termLen], ";")
					}
					i = j
					continue
				}
			}
			r, size := utf8DecodeNext(line[i:])
			rw := lipgloss.Width(string(r))
			if row == targetY && targetX >= col && targetX < col+rw && activeURL != "" {
				if safe, ok := isSafeHTTPURL(activeURL); ok {
					return safe
				}
			}
			col += rw
			i += size
		}
	}

	plain := stripAllANSIAndOSC(lines[targetY])
	for _, loc := range bareURLRe.FindAllStringIndex(plain, -1) {
		startCol := lipgloss.Width(plain[:loc[0]])
		u, _ := trimTrailingURLPunct(plain[loc[0]:loc[1]])
		endCol := startCol + lipgloss.Width(u)
		if targetX >= startCol && targetX < endCol {
			if safe, ok := isSafeHTTPURL(u); ok {
				return safe
			}
		}
	}
	return ""
}

func utf8DecodeNext(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}
