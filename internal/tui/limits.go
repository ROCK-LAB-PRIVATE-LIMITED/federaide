package tui

import (
	"fmt"
	"maps"
	"math"
	"strconv"
	"strings"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

var limitSpecs = []config.IDELimit{
	config.EditorFile,
	config.EditorLines,
	config.EditorTabs,
	config.EditorUndo,
	config.EditorCSVRows,
	config.EditorCSVCells,
	config.EditorCSVUndo,
	config.EditorEntries,
	config.SelectionEntries,
	config.SelectionCopy,
	config.SelectionForward,
	config.EditorTerminalRows,
	config.EditorTerminalColumns,
	config.EditorTerminalPaste,
	config.EditorInput,
	config.ImageSearchCount,
}
var limitLabels = map[string]string{
	config.EditorFile.Key:            "ide_limit_file",
	config.EditorLines.Key:           "ide_limit_lines",
	config.EditorTabs.Key:            "ide_limit_tabs",
	config.EditorUndo.Key:            "ide_limit_undo",
	config.EditorCSVRows.Key:         "ide_limit_csv_rows",
	config.EditorCSVCells.Key:        "ide_limit_csv_cells",
	config.EditorCSVUndo.Key:         "ide_limit_csv_undo",
	config.EditorEntries.Key:         "ide_limit_folder_entries",
	config.SelectionEntries.Key:      "ide_limit_selection_entries",
	config.SelectionCopy.Key:         "ide_limit_copy",
	config.SelectionForward.Key:      "ide_limit_forward",
	config.EditorTerminalRows.Key:    "ide_limit_terminal_rows",
	config.EditorTerminalColumns.Key: "ide_limit_terminal_columns",
	config.EditorTerminalPaste.Key:   "ide_limit_terminal_paste",
	config.ImageSearchCount.Key:      "image_results",
	config.EditorInput.Key:           "ide_limit_input_chars",
}

// IDE workers and key handlers share an immutable snapshot. Reload only on
// startup and after a successful settings write.
var currentIDELimits atomic.Pointer[config.IDELimits]

func setIDELimits(values config.IDELimits) {
	snapshot := maps.Clone(values)
	currentIDELimits.Store(&snapshot)
}

func editorLimit(spec config.IDELimit) int { return editorLimitFor(spec, iphoneMode.Load()) }
func editorLimitFor(spec config.IDELimit, lowMem bool) int {
	var values config.IDELimits
	if p := currentIDELimits.Load(); p != nil {
		values = *p
	}
	return spec.Value(values, lowMem)
}

func limitValue(spec config.IDELimit, values config.IDELimits) string {
	value := spec.Value(values, iphoneMode.Load())
	if value == math.MaxInt {
		return "unlimited"
	}
	if spec.Bytes {
		return fmt.Sprintf("%d KiB", value/1024)
	}
	return strconv.Itoa(value)
}

func limitNodes() []cmdNode {
	var values config.IDELimits
	if p := currentIDELimits.Load(); p != nil {
		values = *p
	}
	nodes := []cmdNode{{Name: "reset", Desc: uiText("ide_limits_reset"), AutoGo: true}}
	for _, spec := range limitSpecs {
		nodes = append(nodes, cmdNode{Name: spec.Key, Desc: currentDesc(uiText(limitLabels[spec.Key]), limitValue(spec, values)), NeedsArg: true, Children: []cmdNode{
			{Name: "unlimited", AutoGo: true, Desc: uiText("ide_limits_unlimited")},
			{Name: "reset", AutoGo: true, Desc: uiText("ide_limits_reset")},
		}})
	}
	return nodes
}

func (m *Model) handleLimits(args []string) tea.Cmd {
	values, spec, changed, err := config.ApplyIDELimits(limitSpecs, args)
	if err == config.ErrInvalidIDELimit {
		return m.showToast(toastError, uiText("ide_limits_usage"))
	}
	if err != nil {
		return m.showToast(toastError, uiText("save_failed")+err.Error())
	}
	if changed {
		setIDELimits(values)
		if spec.Key == "" {
			return m.showToast(toastSuccess, uiText("ide_limits_restored"))
		}
		return m.showToast(toastSuccess, spec.Key+" = "+limitValue(spec, values))
	}
	var summary strings.Builder
	if spec.Key != "" {
		fmt.Fprintf(&summary, uiText("ide_limit_current"), spec.Key, limitValue(spec, values), limitValue(spec, nil), spec.Key)
	} else {
		for _, s := range limitSpecs {
			fmt.Fprintf(&summary, "%s = %s · %s\n", s.Key, limitValue(s, values), uiText(limitLabels[s.Key]))
		}
		summary.WriteString(uiText("ide_limits_usage"))
	}
	m.appendLog(uiText("ide_limits_title"), summary.String())
	return nil
}
