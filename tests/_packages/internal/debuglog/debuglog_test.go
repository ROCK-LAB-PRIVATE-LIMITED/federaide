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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisabledIsNoopAndPreservesPanic(t *testing.T) {
	if enabled.Load() {
		t.Fatalf("expected debuglog disabled by default")
	}
	SetPhase("noop")
	Log("should not log anything")
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		defer Recover("testThread")
		panic("boom")
	}()
	if !panicked {
		t.Fatalf("expected Recover to re-panic")
	}
}

func TestEnabledLogsThreadPanicAndPhase(t *testing.T) {
	tmp := t.TempDir()
	lp := filepath.Join(tmp, "debug.log")
	gotPath, err := Init(lp)
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer Close()

	if !enabled.Load() {
		t.Fatalf("expected enabled.Load() == true")
	}
	SetPhase("test_phase")
	Log("health check ok")

	func() {
		defer RecoverWorker("worker-alpha")
		panic("simulated failure")
	}()

	data, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("read log failed: %v", err)
	}
	txt := string(data)
	for _, want := range []string{"phase -> test_phase", "health check ok", "[WORKER PANIC] thread=worker-alpha", "simulated failure"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("expected %q in debug log:\n%s", want, txt)
		}
	}
}
