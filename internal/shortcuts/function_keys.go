// Package shortcuts defines keyboard bindings shared by Fedlite's frontends.
package shortcuts

import "maps"

const (
	CycleView    = "cycle_view"
	CreateFolder = "ide_create_folder"
	ChangeFolder = "ide_change_folder"
	PythonVenv   = "ide_venv_manager"
	HoldMic      = "hold_mic"
)

var functionKeys = map[string]string{
	"F1":  "/team",
	"F2":  "/sessions",
	"F3":  "/settings",
	"F4":  "/edit",
	"F5":  "/agents",
	"F6":  CycleView,
	"F7":  CreateFolder,
	"F8":  ChangeFolder,
	"F9":  "/runsettings",
	"F10": PythonVenv,
	"F12": HoldMic,
}

// FunctionKeyAction returns the action for a key named F1 through F12.
func FunctionKeyAction(key string) string { return functionKeys[key] }

// FunctionKeys returns a snapshot for GUI frontends.
func FunctionKeys() map[string]string { return maps.Clone(functionKeys) }
