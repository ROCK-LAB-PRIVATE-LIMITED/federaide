package selfupdate

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAndroidExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix executable paths")
	}

	dir := t.TempDir()
	binary := filepath.Join(dir, "federaide")
	if err := os.WriteFile(binary, nil, 0755); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	binary = filepath.Join(dir, "federaide")
	alias := filepath.Join(dir, "federaide-alias")
	if err := os.Symlink(binary, alias); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", dir)
	t.Chdir(dir)
	for _, argv0 := range []string{binary, "federaide", "./federaide", alias} {
		got, err := androidExecutable(argv0)
		if err != nil || got != binary {
			t.Errorf("androidExecutable(%q) = %q, %v, want %q", argv0, got, err, binary)
		}
	}

	if _, err := androidExecutable("missing"); err == nil {
		t.Fatal("missing launch path should fail")
	}
}

func TestIsAndroidLinker(t *testing.T) {
	for _, path := range []string{
		"/apex/com.android.runtime/bin/linker64",
		"/apex/com.android.runtime/bin/linker",
		"/system/bin/linker64",
		"/system/bin/linker",
	} {
		if !isAndroidLinker(path) {
			t.Errorf("did not recognize Android linker %q", path)
		}
	}
	if isAndroidLinker("/data/data/com.termux/files/usr/bin/federaide") {
		t.Fatal("recognized Termux's FEDERaiDE binary as the Android linker")
	}
}
