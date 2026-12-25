package config

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// IDELimits stores only overrides. An absent entry follows the platform
// default. Zero explicitly removes the app's limit.
type IDELimits map[string]int64

type IDELimit struct {
	Key          string
	Bytes        bool
	Default, ISH int64
}

var (
	ImageSearchCount      = IDELimit{"image_results", false, 5, 5}
	EditorFile            = IDELimit{"file", true, 4 << 20, 512 << 10}
	EditorLines           = IDELimit{"lines", false, 0, 8192}
	EditorTabs            = IDELimit{"tabs", false, 8, 3}
	EditorUndo            = IDELimit{"undo", false, 256, 256}
	EditorCSVRows         = IDELimit{"csv_rows", false, 65536, 8192}
	EditorCSVCells        = IDELimit{"csv_cells", false, 250000, 24000}
	EditorCSVUndo         = IDELimit{"csv_undo", false, 32, 32}
	EditorEntries         = IDELimit{"folder_entries", false, 0, 4096}
	SelectionEntries      = IDELimit{"selection_entries", false, 0, 4096}
	SelectionCopy         = IDELimit{"copy", true, 0, 256 << 10}
	SelectionForward      = IDELimit{"forward", true, 2 << 20, 256 << 10}
	EditorTerminalRows    = IDELimit{"terminal_rows", false, 512, 128}
	EditorTerminalColumns = IDELimit{"terminal_columns", false, 2048, 1024}
	EditorTerminalPaste   = IDELimit{"terminal_paste", true, 64 << 10, 64 << 10}
	EditorInput           = IDELimit{"input_chars", false, 4096, 4096}
)

func (spec IDELimit) Value(overrides IDELimits, ish bool) int {
	n, ok := overrides[spec.Key]
	if !ok || n < 0 {
		n = spec.Default
		if ish {
			n = spec.ISH
		}
	}
	if n == 0 || n >= math.MaxInt {
		return math.MaxInt
	}
	return int(n)
}

func (spec IDELimit) parse(args []string) (int64, bool) {
	if len(args) == 2 && spec.Bytes {
		switch strings.ToLower(args[1]) {
		case "kb", "kib", "mb", "mib", "gb", "gib":
		default:
			return 0, false
		}
	} else if len(args) != 1 {
		return 0, false
	}
	raw := strings.Join(args, "")
	return spec.parseValue(raw)
}

func (spec IDELimit) parseValue(raw string) (int64, bool) {
	raw = strings.ToLower(raw)
	if raw == "unlimited" || raw == "0" {
		return 0, true
	}
	scale := int64(1)
	if spec.Bytes {
		scale = 1024
		for _, unit := range []struct {
			suffix string
			factor int64
		}{
			{"gib", 1 << 30}, {"gb", 1 << 30}, {"mib", 1 << 20}, {"mb", 1 << 20}, {"kib", 1 << 10}, {"kb", 1 << 10},
		} {
			if strings.HasSuffix(raw, unit.suffix) {
				scale = unit.factor
				raw = strings.TrimSuffix(raw, unit.suffix)
				break
			}
		}
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 || n > (math.MaxInt-1)/scale {
		return 0, false
	}
	return n * scale, true
}

// ApplyIDELimits accepts the same command in the TUI and app bridge.
// A zero spec identifies the whole list. Read-only queries never write.
func ApplyIDELimits(specs []IDELimit, args []string) (values IDELimits, spec IDELimit, changed bool, err error) {
	gs := LoadGlobalSettings()
	if len(args) == 0 || len(args) == 1 && strings.EqualFold(args[0], "list") {
		return gs.IDELimits, spec, false, nil
	}
	if len(args) == 1 && strings.EqualFold(args[0], "reset") {
		for _, s := range specs {
			delete(gs.IDELimits, s.Key)
		}
	} else {
		for _, s := range specs {
			if strings.EqualFold(args[0], s.Key) {
				spec = s
				break
			}
		}
		if spec.Key == "" {
			return nil, spec, false, ErrInvalidIDELimit
		}
		if len(args) == 1 {
			return gs.IDELimits, spec, false, nil
		}
		if len(args) == 2 && strings.EqualFold(args[1], "reset") {
			delete(gs.IDELimits, spec.Key)
		} else {
			value, ok := spec.parse(args[1:])
			if !ok {
				return nil, spec, false, ErrInvalidIDELimit
			}
			if gs.IDELimits == nil {
				gs.IDELimits = IDELimits{}
			}
			gs.IDELimits[spec.Key] = value
		}
	}
	return gs.IDELimits, spec, true, SaveGlobalSettings(gs)
}

var ErrInvalidIDELimit = errors.New("invalid IDE limit")
