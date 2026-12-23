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
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/debuglog"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/selfupdate"
	"github.com/rock-lab/fedlite/internal/tools"
)

type CLIOptions struct {
	BinaryName   string
	UseAltScreen bool
	PrintMCPWarn bool
}

func ParseCLIArgs(args []string) (workspace string, resumeOffset int, initialPrompt string, showHelp bool, parseErr string) {
	workspace, resumeOffset, initialPrompt, showHelp, _, _, _, parseErr = parseCLIArgsFull(args)
	return
}

// Translate both the installer shortcut and subcommand before parsing flags.
// Keep the path in one argument, including spaces, and resolve it before chdir.
func ideLaunchArgs(program string, args []string) []string {
	if filepath.Base(program) != "ide" {
		if len(args) == 0 || args[0] != "ide" {
			return args
		}
		args = args[1:]
	}
	path := "."
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		path, args = args[0], args[1:]
	}
	return append([]string{"--ide=" + path}, args...)
}

func parseCLIArgsFull(args []string) (workspace string, resumeOffset int, initialPrompt string, showHelp bool, debugMode bool, idePath *string, recordArgs []string, parseErr string) {
	isDigits := func(s string) bool {
		if s == "" {
			return false
		}
		for _, r := range s {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	hasPrompt := false
	hasResume := false
	recordFrom := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help" || arg == "-help":
			showHelp = true
		case arg == "-debug" || arg == "--debug":
			debugMode = true
		case arg == "-rec" || arg == "-record" || arg == "--record":
			if recordArgs == nil {
				recordArgs = make([]string, 0, len(args)-1)
			}
			recordArgs = append(recordArgs, args[recordFrom:i]...)
			recordFrom = i + 1
		case arg == "--ide":
			idePath = new(string)
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				*idePath = args[i]
			}
		case strings.HasPrefix(arg, "--ide="):
			path := strings.TrimPrefix(arg, "--ide=")
			idePath = &path
		case arg == "-p" || arg == "--prompt":
			if i+1 >= len(args) {
				return "", 0, "", false, false, nil, nil, uiText("cli_prompt_requires_string")
			}
			hasPrompt = true
			initialPrompt = args[i+1]
			i++
		case strings.HasPrefix(arg, "-p=") || strings.HasPrefix(arg, "--prompt="):
			hasPrompt = true
			initialPrompt = strings.SplitN(arg, "=", 2)[1]
		case arg == "-r" || arg == "--resume":
			hasResume = true
			resumeOffset = 1
			if i+1 < len(args) && isDigits(args[i+1]) {
				if n, err := strconv.Atoi(args[i+1]); err == nil && n > 0 {
					resumeOffset = n
				}
				i++
			}
		case strings.HasPrefix(arg, "-r=") || strings.HasPrefix(arg, "--resume="):
			hasResume = true
			val := strings.SplitN(arg, "=", 2)[1]
			resumeOffset = 1
			if isDigits(val) {
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					resumeOffset = n
				}
			}
		case arg == "-workspace" || arg == "--workspace":
			if i+1 < len(args) {
				workspace = strings.TrimSpace(args[i+1])
				i++
			}
		case strings.HasPrefix(arg, "-workspace=") || strings.HasPrefix(arg, "--workspace="):
			workspace = strings.TrimSpace(strings.SplitN(arg, "=", 2)[1])
		case strings.HasPrefix(arg, "-"):
			continue
		default:
			if workspace == "" {
				workspace = strings.TrimSpace(arg)
			}
		}
	}
	if hasPrompt && hasResume {
		return "", 0, "", false, debugMode, nil, nil, uiText("cli_prompt_resume_conflict")
	}
	if recordArgs != nil {
		recordArgs = append(recordArgs, args[recordFrom:]...)
	}
	return workspace, resumeOffset, initialPrompt, showHelp, debugMode, idePath, recordArgs, ""
}

func clearTerminal() {
	output := termenv.NewOutput(os.Stdout, termenv.WithProfile(termenv.Ascii))
	restore, err := termenv.EnableVirtualTerminalProcessing(output)
	if err != nil {
		return
	}
	defer func() { _ = restore() }()
	_, _ = os.Stdout.WriteString(ansi.EraseEntireDisplay + ansi.EraseEntireScreen + ansi.CursorHomePosition)
}

// Bubble Tea writes the screen switch separately from the frame. Toggle
// Kitty keyboard reporting on that screen's own stack to keep Ctrl+Shift+K.
// Keep each renderer row on one physical row even when the terminal and Go
// disagree on the cell width of a grapheme.
type altScreenKeyboardOutput struct {
	background *screenBackground
	*os.File
	inline          bool
	clearScrollback bool
	keyboardFlags   int
}

func terminalBackground(iphone, inline bool) *screenBackground {
	// Full-frame painting is expensive under iSH's x86 emulation.
	if iphone && os.Getenv("FEDERAIDE_IOS_BACKGROUND") != "1" {
		return nil
	}
	bg := &screenBackground{out: os.Stdout}
	if iphone && inline {
		bg.primary = &primarySurface{}
	}
	return bg
}

func (out altScreenKeyboardOutput) Write(frame []byte) (int, error) {
	if out.background != nil && out.background.primary != nil {
		return out.background.primary.write(out.File, frame)
	}
	return out.File.Write(frame)
}

func (out altScreenKeyboardOutput) WriteString(s string) (int, error) {
	if s == ansi.CursorHomePosition && out.background != nil && out.background.primary != nil {
		out.background.primary.home()
	}
	switch s {
	case ansi.SetAltScreenSaveCursorMode:
		if out.clearScrollback {
			if _, err := out.File.WriteString(ansi.EraseEntireDisplay); err != nil {
				return 0, err
			}
		}
		n, err := out.File.WriteString(s)
		if err == nil {
			out.background.apply()
			_, err = out.File.WriteString(terminalScreenEnter(out.keyboardFlags))
		}
		return n, err
	case ansi.ResetAltScreenSaveCursorMode:
		_, _ = out.File.WriteString(terminalScreenLeave(out.keyboardFlags))
		n, err := out.File.WriteString(s)
		if err == nil && out.inline {
			out.background.apply()
			_, err = out.File.WriteString(ansi.ResetModeAutoWrap)
		}
		return n, err
	}
	return out.File.WriteString(s)
}

func terminalScreenEnter(flags int) string {
	if flags == 0 {
		return ansi.ResetModeAutoWrap
	}
	return ansi.ResetModeAutoWrap + ansi.PushKittyKeyboard(flags)
}

func terminalScreenLeave(flags int) string {
	if flags == 0 {
		return ansi.SetModeAutoWrap
	}
	return ansi.PopKittyKeyboard(1) + ansi.SetModeAutoWrap
}

func terminalKeyboardFlags(platform string, iphone bool) int {
	// Bubble Tea v1's Windows console reader receives individual key records.
	// Kitty reports can arrive as literal characters instead of ANSI messages.
	if platform == "windows" {
		return 0
	}
	if iphone {
		return ansi.KittyDisambiguateEscapeCodes
	}
	return ansi.KittyDisambiguateEscapeCodes | ansi.KittyReportEventTypes
}

func RunCLI(opts CLIOptions) {
	if len(os.Args) >= 2 && os.Args[1] == "--convert-embedding-model" {
		os.Exit(memory.RunEmbeddingConversionWorker(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "--render-image" {
		os.Exit(tools.RunImageRenderWorker(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "--git-askpass-client" {
		os.Exit(gitauth.RunAskpassClient(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "--render-pdf" {
		os.Exit(tools.RunPDFRenderWorker(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "--make-pdf" {
		os.Exit(tools.RunMakePDFWorker(os.Args[2:]))
	}

	setUILanguage(config.LoadGlobalSettings().UILanguage)
	ws, resumeOffset, initialPrompt, showHelp, debugMode, idePath, recordArgs, parseErr := parseCLIArgsFull(ideLaunchArgs(os.Args[0], os.Args[1:]))
	if parseErr != "" {
		fmt.Fprintf(os.Stderr, uiText("error_s"), parseErr)
		os.Exit(1)
	}
	// Older updaters only replace the binary. Repair on any normal invocation,
	// including --help and non-TTY launches, before switching workspaces.
	if exe, err := selfupdate.Executable(); err == nil && ideInstallPath(exe) != "" {
		if err := ensureIDELauncher(exe); err != nil {
			fmt.Fprintln(os.Stderr, fmt.Sprintf(uiText("ide_shortcut_failed"), err))
		}
	}
	if showHelp {
		bin := opts.BinaryName
		if bin == "" {
			bin = "federaide"
		}
		fmt.Printf(uiText("usage_s_workspace_path_workspace_dir_ide"), bin)
		return
	}
	if idePath == nil && ws != "" {
		if info, err := os.Stat(ws); err == nil && info.Mode().IsRegular() {
			path := ws
			idePath, ws = &path, ""
		}
	}
	if idePath != nil && strings.TrimSpace(*idePath) != "" {
		absolute, err := filepath.Abs(*idePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, uiText("cannot_resolve_ide_path_v"), err)
			os.Exit(1)
		}
		idePath = &absolute
	}
	if recordArgs != nil {
		recorded, err := recordCLI(ws, recordArgs)
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() > 0 {
				os.Exit(exitErr.ExitCode())
			}
			fmt.Fprintf(os.Stderr, uiText("cli_recording_error"), err)
			os.Exit(1)
		}
		if recorded {
			return
		}
	}
	interactiveOutput := term.IsTerminal(os.Stdout.Fd())
	if interactiveOutput {
		clearTerminal()
	}
	if debugMode {
		if lp, dErr := debuglog.Init(""); dErr == nil {
			fmt.Fprintf(os.Stderr, uiText("debug_arm_s_length_diagnostics_enabled_s"), lp)
			defer debuglog.Close()
		} else {
			fmt.Fprintf(os.Stderr, uiText("debug_failed_to_initialize_debug_log_v"), dErr)
		}
		defer debuglog.Recover("main")
		debuglog.SetPhase("boot")
		debuglog.Log("starting binary=%s pid=%d", opts.BinaryName, os.Getpid())
	}

	debuglog.SetPhase("init_hooks")
	hooks := NewHooks()
	defer hooks.Close()

	debuglog.SetPhase("init_orchestrator")
	orch, err := orchestrator.New(ws, hooks)
	if err != nil {
		debuglog.Log("orchestrator.New failed: %s", debuglog.CompactErr(err))
		fmt.Fprintf(os.Stderr, uiText("initialization_error_v"), err)
		os.Exit(1)
	}
	orchClosed := false
	defer func() {
		if !orchClosed {
			_ = orch.Close()
		}
	}()

	_ = os.Chdir(orch.Paths.WorkspaceDir())

	debuglog.SetPhase("init_mcp")
	if !orch.Keystore.NeedsUnlock() {
		mcpCtx, mcpCancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := orch.InitMCP(mcpCtx, false); err != nil {
			debuglog.Log("InitMCP failed")
			if opts.PrintMCPWarn {
				fmt.Fprintf(os.Stderr, uiText("warning_mcp_init_encountered_error_v"), err)
			}
		}
		mcpCancel()
	}

	debuglog.SetPhase("init_tui")
	model := NewModel(orch, hooks)
	model.ApplyResumeFlag(resumeOffset)
	model.ApplyPromptFlag(initialPrompt)
	if idePath != nil {
		model.ideStartup = model.openIDE(*idePath)
	}

	var progOpts []tea.ProgramOption
	useAltScreen := opts.UseAltScreen || interactiveOutput && model.chatViewport != nil
	if useAltScreen {
		progOpts = append(progOpts, tea.WithAltScreen())
	}
	inline := interactiveOutput && !useAltScreen
	keyboardFlags := terminalKeyboardFlags(runtime.GOOS, iphoneMode.Load())
	if interactiveOutput {
		model.background = terminalBackground(iphoneMode.Load(), inline)
		model.background.set(model.sty.Palette.BgBase)
		progOpts = append(progOpts, tea.WithOutput(altScreenKeyboardOutput{background: model.background, File: os.Stdout, inline: inline, clearScrollback: iphoneMode.Load(), keyboardFlags: keyboardFlags}))
		if model.chatViewport != nil && model.mouseOn {
			progOpts = append(progOpts, tea.WithMouseCellMotion())
		}
	}
	p := tea.NewProgram(&model, progOpts...)
	hooks.SetProgram(p)

	debuglog.SetPhase("tui_running")
	// Keep the main screen's keyboard mode on its own stack so modal
	// alternate screens and the shell retain their original modes.
	if inline {
		_, _ = os.Stdout.WriteString(terminalScreenEnter(keyboardFlags))
	}
	func() {
		defer model.background.reset()
		_, err = p.Run()
	}()
	model.stopVoice()
	model.stopMic()
	if model.reindex != nil {
		model.reindex.cancel()
	}
	model.shutdownIDE()
	if model.idePreferencesRevision > 0 {
		if saveErr := model.idePreferencesWriter.save(*model.idePreferences, model.idePreferencesRevision); saveErr != nil {
			fmt.Fprintln(os.Stderr, uiText("could_not_save_ide_preferences"), saveErr)
		}
	}
	if inline {
		_, _ = os.Stdout.WriteString(terminalScreenLeave(keyboardFlags))
	}
	if interactiveOutput {
		clearTerminal()
	}
	if err != nil {
		debuglog.Log("p.Run failed: %s", debuglog.CompactErr(err))
		fmt.Fprintf(os.Stderr, uiText("tui_error_v"), err)
		os.Exit(1)
	}
	debuglog.SetPhase("shutdown")
	if model.uninstall != nil && model.uninstall.confirmed {
		hooks.Close()
		_ = orch.Close()
		orchClosed = true
		debuglog.Close()
		if err := model.uninstall.remove(); err != nil {
			fmt.Fprintln(os.Stderr, fmt.Sprintf(uiText("uninstall_failed"), err))
			os.Exit(1)
		}
		fmt.Println(uiText("uninstall_finished"))
	}
}
