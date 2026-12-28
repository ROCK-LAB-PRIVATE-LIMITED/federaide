package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
)

type ideRunConfig struct {
	Executable string `json:"executable"`
	Flags      string `json:"flags"`
}

var ideLanguages = map[string]string{
	".py": "python", ".go": "go", ".js": "javascript", ".mjs": "javascript", ".cjs": "javascript",
	".sh": "bash", ".bash": "bash", ".ps1": "powershell", ".bat": "batch", ".cmd": "batch",
	".jl": "julia", ".nim": "nim", ".zig": "zig", ".c": "c", ".cc": "cpp", ".cpp": "cpp",
	".cxx": "cpp", ".rs": "rust", ".f": "fortran", ".f90": "fortran", ".html": "html",
	".htm": "html",
}

func ideRunLanguages() []string {
	var languages []string
	for _, lang := range ideLanguages {
		if !slices.Contains(languages, lang) {
			languages = append(languages, lang)
		}
	}
	slices.Sort(languages)
	return languages
}

func defaultIDERunConfig(language string) ideRunConfig {
	file := `"{file}"`
	switch language {
	case "python":
		return ideRunConfig{"python", "-u " + file}
	case "go":
		return ideRunConfig{"go", "run " + file}
	case "javascript":
		return ideRunConfig{"node", file}
	case "bash":
		return ideRunConfig{"bash", file}
	case "powershell":
		shell := "pwsh"
		if runtime.GOOS == "windows" {
			shell = "powershell"
		}
		return ideRunConfig{shell, "-NoProfile -File " + file}
	case "batch":
		if runtime.GOOS == "windows" {
			return ideRunConfig{"cmd.exe", "/c " + file}
		}
		return ideRunConfig{"echo", `"Batch files require Windows."`}
	case "html":
		return ideRunConfig{"echo", `"HTML has no terminal runner."`}
	case "julia":
		return ideRunConfig{"julia", file}
	case "nim":
		return ideRunConfig{"nim", "c -r " + file}
	case "zig":
		return ideRunConfig{"zig", "run " + file}
	}
	compiler := map[string]string{"c": "gcc", "cpp": "g++", "rust": "rustc", "fortran": "gfortran"}[language]
	if compiler == "" {
		return ideRunConfig{}
	}
	flags := file + ` -o "{output}" && "{output}"`
	if runtime.GOOS == "windows" {
		flags = file + ` -o "{output}"; if ($LASTEXITCODE -eq 0) { & "{output}" }`
	}
	return ideRunConfig{compiler, flags}
}

func effectiveDefaultIDERunConfig(language, team string) ideRunConfig {
	cfg := defaultIDERunConfig(language)
	switch language {
	case "python":
		if runtime.GOOS == "windows" {
			if info, err := os.Stat(filepath.Join(team, "defaultVenv", "Scripts", "python.exe")); err == nil && !info.IsDir() {
				return cfg
			}
			python, pythonErr := exec.LookPath("python.exe")
			// Prefer an installed interpreter, then the launcher over a
			// WindowsApps alias that may only open the Store.
			if pythonErr == nil && !strings.EqualFold(filepath.Base(filepath.Dir(python)), "WindowsApps") {
				return cfg
			}
			if _, err := exec.LookPath("py.exe"); err == nil {
				cfg.Executable = "py.exe"
			} else if pythonErr != nil {
				if _, err := exec.LookPath("python3.exe"); err == nil {
					cfg.Executable = "python3.exe"
				}
			}
			return cfg
		}
		python := filepath.Join(team, "defaultVenv", "bin", "python")
		if _, err := os.Stat(python); err != nil {
			if _, err := exec.LookPath("python3"); err == nil {
				cfg.Executable = "python3"
			}
		}
	case "bash":
		if _, err := exec.LookPath(cfg.Executable); err != nil {
			cfg.Executable = "sh"
		}
	}
	return cfg
}

func ideRunSettingsPath() string {
	return filepath.Join(config.SysDir(), "ide_run.json")
}

func loadIDERunConfigs() (map[string]ideRunConfig, error) {
	configs := make(map[string]ideRunConfig)
	data, err := os.ReadFile(ideRunSettingsPath())
	if os.IsNotExist(err) {
		return configs, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &configs); err != nil {
		return nil, fmt.Errorf(uiText("read_ide_run_settings_w"), err)
	}
	if configs == nil {
		configs = make(map[string]ideRunConfig)
	}
	return configs, nil
}

func ideShell() (args []string, powershell bool, err error) {
	if runtime.GOOS == "windows" {
		for _, name := range []string{"powershell.exe", "pwsh.exe"} {
			if shell, err := exec.LookPath(name); err == nil {
				return []string{shell, "-NoLogo", "-NoProfile"}, true, nil
			}
		}
		return nil, false, errors.New(uiText("no_interactive_shell_found"))
	}
	if shell := os.Getenv("SHELL"); shell != "" {
		if shell, err := exec.LookPath(shell); err == nil {
			return []string{shell, "-i"}, false, nil
		}
	}
	for _, name := range []string{"bash", "sh"} {
		if shell, err := exec.LookPath(name); err == nil {
			return []string{shell, "-i"}, false, nil
		}
	}
	return nil, false, errors.New(uiText("no_interactive_shell_found"))
}

func ideRunCommand(path, team string, powershell bool) (command, temp string, env []string, err error) {
	language := ideLanguages[strings.ToLower(filepath.Ext(path))]
	if language == "" {
		return "", "", nil, fmt.Errorf(uiText("no_runner_for_s"), filepath.Base(path))
	}
	configs, err := loadIDERunConfigs()
	if err != nil {
		return "", "", nil, err
	}
	cfg, configured := configs[language]
	if !configured {
		cfg = effectiveDefaultIDERunConfig(language, team)
	}
	if cfg.Executable == "" {
		return "", "", nil, fmt.Errorf(uiText("set_an_executable_with_runsettings_s"), language)
	}
	output := ""
	if strings.Contains(cfg.Flags, "{output}") {
		temp, err = os.MkdirTemp("", "federaide-run-")
		if err != nil {
			return "", "", nil, err
		}
		output = filepath.Join(temp, "run")
		if runtime.GOOS == "windows" {
			output += ".exe"
		}
	}
	quote := func(value string) string {
		if powershell {
			return "'" + strings.ReplaceAll(value, "'", "''") + "'"
		}
		return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
	}
	command = quote(cfg.Executable)
	if powershell {
		command = "& " + command
	}
	if flags := strings.TrimSpace(cfg.Flags); flags != "" {
		vars := []ideRunVariable{
			{"{file}", "FEDLITE_IDE_FILE", path},
			{"{file_no_ext}", "FEDLITE_IDE_FILE_NO_EXT", strings.TrimSuffix(path, filepath.Ext(path))},
			{"{output}", "FEDLITE_IDE_OUTPUT", output},
		}
		for _, variable := range vars {
			env = append(env, variable.name+"="+variable.value)
		}
		command += " " + expandIDEFlags(flags, vars, powershell)
	}
	return command, temp, env, nil
}

type ideRunVariable struct{ token, name, value string }

// Keep file names out of shell syntax. Expanding paths as variables also
// handles flags that combine a placeholder with a prefix or suffix.
func expandIDEFlags(flags string, vars []ideRunVariable, powershell bool) string {
	var out strings.Builder
	var quote byte
	escape := byte('\\')
	if powershell {
		escape = 96 // PowerShell's backtick.
	}
	for i := 0; i < len(flags); {
		c := flags[i]
		if c == escape && quote != '\'' && i+1 < len(flags) {
			out.WriteString(flags[i : i+2])
			i += 2
			continue
		}
		if c == '"' || c == '\'' {
			if quote == 0 {
				quote = c
			} else if quote == c {
				quote = 0
			}
		}
		matched := false
		if c == '{' {
			for _, variable := range vars {
				if !strings.HasPrefix(flags[i:], variable.token) {
					continue
				}
				reference := "$" + variable.name
				if powershell {
					reference = "${env:" + variable.name + "}"
				}
				switch {
				case quote == '"' && powershell:
					out.WriteString(reference)
				case quote == '"':
					// Separate the variable name from any suffix in the
					// same shell word, including under Fish.
					out.WriteString("\"\"" + reference + "\"\"")
				case quote == '\'' && powershell:
					out.WriteString(strings.ReplaceAll(variable.value, "'", "''"))
				case quote == '\'':
					out.WriteString("'\"" + reference + "\"'")
				default:
					out.WriteString("\"" + reference + "\"")
				}
				i += len(variable.token)
				matched = true
				break
			}
		}
		if !matched {
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}
