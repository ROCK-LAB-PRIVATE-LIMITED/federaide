package tui

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/shortcuts"
)

type noMemoryShortcutMsg struct{}
type openIDEShortcutMsg struct{}
type microphoneReleaseKey tea.KeyType
type microphonePressKey struct {
	key    tea.KeyType
	repeat bool
}

// Bubble Tea v1 exposes unhandled CSI input through its formatted message.
// Decode modified keys here, before the overlay or text input handles them.
func normalizeTerminalKey(msg tea.Msg, extendedNavigation bool) tea.Msg {
	if _, ok := msg.(tea.KeyMsg); ok {
		return msg
	}
	value, ok := msg.(fmt.Stringer)
	if !ok {
		return msg
	}
	encoded := value.String()
	if !strings.HasPrefix(encoded, "?CSI[") || !strings.HasSuffix(encoded, "]?") {
		return msg
	}
	fields := strings.Fields(encoded[len("?CSI[") : len(encoded)-2])
	if len(fields) == 0 || len(fields) > 32 {
		return msg
	}
	var data strings.Builder
	for _, field := range fields {
		b, err := strconv.ParseUint(field, 10, 8)
		if err != nil {
			return msg
		}
		data.WriteByte(byte(b))
	}
	raw := data.String()
	final := raw[len(raw)-1]
	params := strings.Split(raw[:len(raw)-1], ";")
	var keyField string
	modifierField := "1"
	desktopKeys := !iphoneMode.Load() || extendedNavigation
	switch {
	case desktopKeys && final >= 'A' && final <= 'D' && len(params) <= 2 && (params[0] == "1" || params[0] == ""):
		// Extended cursor arrows can use A/B/C/D instead of CSI u.
		keyField = [...]string{"57352", "57353", "57351", "57350"}[final-'A']
		if len(params) == 2 {
			modifierField = params[1]
		}
	case extendedNavigation && (final == 'H' || final == 'F') && len(params) <= 2 && (params[0] == "1" || params[0] == ""):
		keyField = "57356"
		if final == 'F' {
			keyField = "57357"
		}
		if len(params) == 2 {
			modifierField = params[1]
		}
	case final == 'u' && len(params) <= 3:
		keyField = params[0]
		if len(params) > 1 {
			modifierField = params[1]
		}
	case final == '~' && len(params) == 3 && params[0] == "27":
		modifierField, keyField = params[1], params[2]
	case desktopKeys && final == '~' && len(params) == 2 && params[0] == "24":
		keyField, modifierField = "57375", params[1]
	case desktopKeys && len(params) <= 2 && (final == '~' || (final >= 'P' && final <= 'S')):
		// Kitty can retain the legacy function-key suffix when reporting events.
		if len(params) == 2 {
			modifierField = params[1]
		}
		if final == '~' {
			keyField = map[string]string{
				"11": "57364", "12": "57365", "13": "57366", "14": "57367", "15": "57368",
				"17": "57369", "18": "57370", "19": "57371", "20": "57372", "21": "57373",
			}[params[0]]
		} else {
			// CSI row;column R without an event is a cursor position report.
			if (params[0] != "1" && params[0] != "") || (final == 'R' && !strings.Contains(modifierField, ":")) {
				return msg
			}
			keyField = [...]string{"57364", "57365", "57366", "57367"}[final-'P']
		}
	default:
		return msg
	}
	keyCode, _, _ := strings.Cut(keyField, ":")
	modifiers, event, _ := strings.Cut(modifierField, ":")
	code, err := strconv.Atoi(keyCode)
	mod, modErr := strconv.Atoi(modifiers)
	if err != nil || modErr != nil || code < 0 || code > utf8.MaxRune || mod < 1 {
		return msg
	}
	if !desktopKeys && code >= 57344 && code <= 63743 {
		return msg
	}

	const shift, alt, ctrl = 1, 2, 4
	bits := (mod - 1) &^ (64 | 128) // Caps Lock and Num Lock.
	var functionKey tea.KeyType
	if code >= 57364 && code <= 57375 {
		functionKey = [...]tea.KeyType{tea.KeyF1, tea.KeyF2, tea.KeyF3, tea.KeyF4, tea.KeyF5, tea.KeyF6,
			tea.KeyF7, tea.KeyF8, tea.KeyF9, tea.KeyF10, tea.KeyF11, tea.KeyF12}[code-57364]
	}
	if !iphoneMode.Load() {
		var micKey tea.KeyType
		switch {
		case functionKey != 0 && bits == 0 && shortcuts.FunctionKeyAction(strings.ToUpper(functionKey.String())) == shortcuts.HoldMic:
			micKey = functionKey
		case (code == 'r' || code == 'R') && bits == ctrl:
			micKey = tea.KeyCtrlR
		}
		if micKey != 0 {
			switch event {
			case "1", "2":
				return microphonePressKey{key: micKey, repeat: event == "2"}
			case "3":
				return microphoneReleaseKey(micKey)
			}
		}
	}
	if event == "3" {
		return nil
	}
	if bits&^(shift|alt|ctrl) != 0 {
		return msg
	}
	if bits == shift|ctrl && (code == 'k' || code == 'K') {
		return noMemoryShortcutMsg{}
	}

	km := tea.KeyMsg{Alt: bits&alt != 0}
	if bits&ctrl != 0 {
		switch c := unicode.ToLower(rune(code)); {
		case c >= 'a' && c <= 'z':
			km.Type = tea.KeyType(c - 'a' + 1)
			return km
		case c == ' ' || c == '@':
			km.Type = tea.KeyCtrlAt
			return km
		case c >= '[' && c <= '_':
			km.Type = tea.KeyType(c - '@')
			return km
		}
	}
	switch code {
	case 57364, 57365, 57366, 57367, 57368, 57369, 57370, 57371, 57372, 57373, 57374, 57375:
		if !desktopKeys || bits != 0 {
			return msg
		}
		if functionKey != tea.KeyF12 && functionKey != tea.KeyF11 && event == "2" {
			return nil
		}
		km.Type = functionKey
	case 8, 127, 57347:
		km.Type = tea.KeyBackspace
	case 9, 57346:
		km.Type = tea.KeyTab
		if bits&shift != 0 {
			km.Type = tea.KeyShiftTab
		}
	case 13, 57345:
		km.Type = tea.KeyEnter
	case 27, 57344:
		km.Type = tea.KeyEscape
	case 57350, 57351, 57352, 57353:
		switch bits & (shift | ctrl) {
		case 0:
			km.Type = [...]tea.KeyType{tea.KeyLeft, tea.KeyRight, tea.KeyUp, tea.KeyDown}[code-57350]
		case shift:
			if !extendedNavigation {
				return msg
			}
			km.Type = [...]tea.KeyType{tea.KeyShiftLeft, tea.KeyShiftRight, tea.KeyShiftUp, tea.KeyShiftDown}[code-57350]
		default:
			return msg
		}
	case 57356, 57357:
		if !extendedNavigation {
			return msg
		}
		var keys [2]tea.KeyType
		switch bits & (shift | ctrl) {
		case 0:
			keys = [2]tea.KeyType{tea.KeyHome, tea.KeyEnd}
		case shift:
			keys = [2]tea.KeyType{tea.KeyShiftHome, tea.KeyShiftEnd}
		case ctrl:
			keys = [2]tea.KeyType{tea.KeyCtrlHome, tea.KeyCtrlEnd}
		case shift | ctrl:
			keys = [2]tea.KeyType{tea.KeyCtrlShiftHome, tea.KeyCtrlShiftEnd}
		}
		km.Type = keys[code-57356]
	default:
		if !unicode.IsPrint(rune(code)) || code >= 57344 && code <= 63743 {
			return msg
		}
		km.Type = tea.KeyRunes
		r := rune(code)
		if bits&shift != 0 {
			r = unicode.ToUpper(r)
		}
		km.Runes = []rune{r}
	}
	return km
}
