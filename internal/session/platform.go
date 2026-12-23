package session

import (
	"os"
	"runtime"
	"strings"
	"sync/atomic"
)

// The iSH build targets linux/386, so GOOS alone cannot identify it.
var ishShell atomic.Bool

func SetISHShell(enabled bool) { ishShell.Store(enabled) }

func PlatformGuidance() string {
	termux := os.Getenv("TERMUX_VERSION") != "" || strings.Contains(os.Getenv("PREFIX"), "/com.termux/files/usr") || os.Getenv("TERMUX_APP_PID") != ""
	return platformGuidance(runtime.GOOS, ishShell.Load(), termux)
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
