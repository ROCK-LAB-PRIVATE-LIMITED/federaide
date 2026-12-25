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

package main

import (
	"os"
	"runtime"
	"runtime/debug"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/memory"
	"github.com/rock-lab/fedlite/internal/tools"
	"github.com/rock-lab/fedlite/internal/tui"
)

var buildStamp = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--office-worker" {
		runtime.GOMAXPROCS(1)
		debug.SetGCPercent(-1)
		os.Exit(tools.RunOfficeWorker())
	}
	if len(os.Args) >= 2 && os.Args[1] == "--render-image" {
		runtime.GOMAXPROCS(1)
		debug.SetGCPercent(-1)
		os.Exit(tools.RunImageRenderWorker(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "--render-pdf" {
		runtime.GOMAXPROCS(1)
		debug.SetGCPercent(-1)
		os.Exit(tools.RunPDFRenderWorker(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "--make-pdf" {
		runtime.GOMAXPROCS(1)
		debug.SetGCPercent(-1)
		os.Exit(tools.RunMakePDFWorker(os.Args[2:]))
	}
	if os.Getenv("COLORTERM") == "" {
		_ = os.Setenv("COLORTERM", "truecolor")
	}
	if os.Getenv("TERM") == "" {
		_ = os.Setenv("TERM", "xterm-256color")
	}

	runtime.GOMAXPROCS(1)
	debug.SetMemoryLimit(120 << 20)
	debug.SetGCPercent(-1)

	// Eliminate 240x go-colorful DistanceHSLuv softfloat loops on 386 softfloat
	lipgloss.SetColorProfile(termenv.TrueColor)

	// Disable features incompatible with iSH's 32-bit emulated userland & iOS memory limits,
	// while enabling device-code OAuth and defaulting embeddings to disabled unless online is configured.
	config.SetDisableOSKeychain(true)
	config.SetLightKDF(true)
	config.SetDefaultEmbeddingProvider("disabled")
	memory.SetLocalEmbeddingsDisabled(true)
	llm.SetPreferDeviceOAuth(true)
	tui.SetIPhoneMode(true)
	tools.SetLowMemoryPDF(true)

	tui.RunCLI(tui.CLIOptions{
		BinaryName: "federaide",
	})
}
