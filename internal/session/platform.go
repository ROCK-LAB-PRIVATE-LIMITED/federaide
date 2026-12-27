package session

import (
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
)

// The iSH build targets linux/386, so GOOS alone cannot identify it.
var ishShell atomic.Bool

func SetISHShell(enabled bool) { ishShell.Store(enabled) }

// Both graphical apps stage the shared bridge under distinct command paths.
// Read the compiled entry point once, independent of the executable filename.
var clientInfo = func() string {
	// Avoid parsing build metadata on memory-constrained iSH.
	if runtime.GOARCH != "386" {
		if build, ok := debug.ReadBuildInfo(); ok {
			return clientGuidance(build.Path)
		}
	}
	return clientGuidance("")
}()

func clientGuidance(command string) string {
	switch command {
	case "github.com/rock-lab/fedlite/cmd/mobile":
		return "Current client: FEDERaiDE Mobile (Android app with a bundled Termux shell)."
	case "github.com/rock-lab/fedlite/cmd/desktop-bridge":
		return "Current client: FEDERaiDE Desktop. The execution environment is a sandbox, independent of the host OS."
	default:
		return "Current client: FEDERaiDE terminal interface."
	}
}

func PlatformGuidance() string {
	termux := os.Getenv("TERMUX_VERSION") != "" || strings.Contains(os.Getenv("PREFIX"), "/com.termux/files/usr") || os.Getenv("TERMUX_APP_PID") != ""
	return clientInfo + " " + platformGuidance(runtime.GOOS, ishShell.Load(), termux)
}

func platformGuidance(goos string, ish, termux bool) string {
	platform := goos
	switch {
	case ish:
		platform = "iOS (iSH shell, 32-bit x86 Linux)"
	case termux && (goos == "android" || goos == "linux"):
		platform = "Android (Termux)"
	case goos == "android":
		platform = "Android"
	case goos == "linux":
		platform = "Linux"
	case goos == "darwin":
		platform = "macOS"
	case goos == "ios":
		platform = "iOS"
	case goos == "windows":
		return "Running on Windows. Use cmd.exe syntax for terminal commands."
	}
	return "Running on " + platform + ". Use sh -c syntax and tools available in this environment."
}
