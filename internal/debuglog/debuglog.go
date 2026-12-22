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

package debuglog

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	enabled      atomic.Bool
	mu           sync.Mutex
	logFile      *os.File
	logPath      string
	currentPhase atomic.Value
	stopCh       chan struct{}
)

func Enabled() bool {
	return enabled.Load()
}

func defaultLogPath() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		dir := filepath.Join(h, ".fedlite")
		if os.MkdirAll(dir, 0o755) == nil {
			return filepath.Join(dir, "fedlite_debug.log")
		}
	}
	return filepath.Join(os.TempDir(), "fedlite_debug.log")
}

func Init(preferredPath string) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if enabled.Load() && logPath != "" {
		return logPath, nil
	}

	target := strings.TrimSpace(preferredPath)
	if target == "" {
		target = defaultLogPath()
	}
	_ = os.MkdirAll(filepath.Dir(target), 0o755)

	if _, err := os.Stat(target); err == nil {
		_ = os.Rename(target, target+".prev")
	}

	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		target = filepath.Join(os.TempDir(), "fedlite_debug.log")
		_ = os.Rename(target, target+".prev")
		f, err = os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return "", err
		}
	}

	logFile = f
	logPath = target
	currentPhase.Store("boot")

	debug.SetTraceback("all")
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})

	enabled.Store(true)

	writeLineLocked("================================================================================")
	writeLineLocked(fmt.Sprintf("FEDERaiDE DEBUG SESSION STARTED (PID=%d OS=%s/%s Go=%s NumCPU=%d GOMAXPROCS=%d)",
		os.Getpid(), runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.NumCPU(), runtime.GOMAXPROCS(0)))
	writeLineLocked(fmt.Sprintf("Log=%s GODEBUG=%q GOEXPERIMENT=%q", logPath, os.Getenv("GODEBUG"), os.Getenv("GOEXPERIMENT")))
	writeLineLocked("Policy: arm's-length diagnostics only (no keystrokes, prompts, chat, or secrets).")
	writeLineLocked("================================================================================")

	installSignalHandler()
	stopCh = make(chan struct{})
	startWatchdog(stopCh)
	return logPath, nil
}

func Close() {
	if !enabled.Load() {
		return
	}
	mu.Lock()
	ch := stopCh
	stopCh = nil
	mu.Unlock()
	if ch != nil {
		close(ch)
	}
	Log("debug session closed cleanly")
	mu.Lock()
	defer mu.Unlock()
	enabled.Store(false)
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	if logFile != nil {
		_ = logFile.Sync()
		_ = logFile.Close()
		logFile = nil
	}
	logPath = ""
}

func SetPhase(phase string) {
	if !enabled.Load() {
		return
	}
	currentPhase.Store(phase)
	Log("phase -> %s", phase)
}

func GetPhase() string {
	if v := currentPhase.Load(); v != nil {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return "unknown"
}

func writeLineLocked(line string) {
	if logFile == nil {
		return
	}
	ts := time.Now().Format("2006-01-02 15:04:05.000")
	_, _ = fmt.Fprintf(logFile, "[%s] [%s] %s\n", ts, GetPhase(), line)
	_ = logFile.Sync()
}

func Log(format string, args ...any) {
	if !enabled.Load() {
		return
	}
	msg := fmt.Sprintf(format, args...)
	msg = strings.ReplaceAll(msg, "\r", " ")
	msg = strings.ReplaceAll(msg, "\n", " | ")
	mu.Lock()
	writeLineLocked(msg)
	mu.Unlock()
}

func DumpGoroutines(reason string) {
	if !enabled.Load() {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if logFile == nil {
		return
	}
	ts := time.Now().Format("2006-01-02 15:04:05.000")
	_, _ = fmt.Fprintf(logFile, "\n[%s] [GOROUTINE DUMP reason=%s]\n", ts, reason)
	_ = pprof.Lookup("goroutine").WriteTo(logFile, 2)
	_, _ = fmt.Fprintf(logFile, "[%s] [END GOROUTINE DUMP]\n\n", ts)
	_ = logFile.Sync()
}

// Recover records any panic with thread name, timestamp, and stack, then re-panics.
func Recover(threadName string) {
	r := recover()
	if r == nil {
		return
	}
	if enabled.Load() {
		mu.Lock()
		if logFile != nil {
			ts := time.Now().Format("2006-01-02 15:04:05.000")
			_, _ = fmt.Fprintf(logFile, "\n[%s] [%s] [PANIC] thread=%s err=%v\n%s\n",
				ts, GetPhase(), threadName, r, string(debug.Stack()))
			_ = logFile.Sync()
		}
		mu.Unlock()
		DumpGoroutines("panic:" + threadName)
	}
	panic(r)
}

// RecoverWorker records a background worker panic and stack without crashing the process.
func RecoverWorker(threadName string, onPanic ...func()) {
	r := recover()
	if r == nil {
		return
	}
	if enabled.Load() {
		mu.Lock()
		if logFile != nil {
			ts := time.Now().Format("2006-01-02 15:04:05.000")
			_, _ = fmt.Fprintf(logFile, "\n[%s] [%s] [WORKER PANIC] thread=%s err=%v\n%s\n",
				ts, GetPhase(), threadName, r, string(debug.Stack()))
			_ = logFile.Sync()
		}
		mu.Unlock()
		DumpGoroutines("worker_panic:" + threadName)
	}
	for _, notify := range onPanic {
		notify()
	}
}

func CompactErr(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 180 {
		return s[:177] + "..."
	}
	return s
}

func startWatchdog(ch <-chan struct{}) {
	go func() {
		defer RecoverWorker("debuglog.watchdog")
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		beat := 0
		for {
			select {
			case <-ch:
				return
			case <-ticker.C:
				beat++
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				Log("[HEARTBEAT #%d] goroutines=%d alloc=%.2fMiB heapInuse=%.2fMiB sys=%.2fMiB numGC=%d",
					beat, runtime.NumGoroutine(),
					float64(m.Alloc)/(1024*1024),
					float64(m.HeapInuse)/(1024*1024),
					float64(m.Sys)/(1024*1024),
					m.NumGC)
			}
		}
	}()
}
