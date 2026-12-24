package tui

import (
	"math"
	"os"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/tools"
)

func TestIDELimits(t *testing.T) {
	old := iphoneMode.Swap(false)
	t.Cleanup(func() { iphoneMode.Store(old); setIDELimits(nil) })
	m := regModel(t)
	run := func(s string) { m.handleSlashCommand("/limits" + s) }
	run("")
	if ideFileLimit() != 4<<20 {
		t.Fatal("default file size")
	}
	path := t.TempDir() + "/large.txt"
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 4<<20+1)), 0600); err != nil {
		t.Fatal(err)
	}
	read := func() error { _, err := readIDEDiskFile(path, ideFileLimit()); return err }
	if err := read(); err == nil || !strings.Contains(err.Error(), "/limits") {
		t.Fatal(err)
	}
	run(" file 8 MiB")
	for _, bad := range []string{"-1", "1 6MiB", "1foo", "999999999999999999GiB"} {
		run(" file " + bad)
	}
	setIDELimits(config.LoadGlobalSettings().IDELimits)
	if ideFileLimit() != 8<<20 || read() != nil {
		t.Fatal("file override")
	}
	iphoneMode.Store(true)
	run(" file reset")
	if ideFileLimit() != 512<<10 || editorLimit(config.EditorLines) != 8192 {
		t.Fatal("iSH defaults")
	}
	m.handleSlashCommand("/ide /limits file unlimited")
	if ideFileLimit() != math.MaxInt || read() != nil {
		t.Fatal("unlimited")
	}
	run(" lines 1")
	disk := ideDiskFile{text: "a\nb"}
	if _, err := disk.openBuffer(ideFileLimit()); err == nil {
		t.Fatal("line cap")
	}
	run(" lines 0")
	if _, err := disk.openBuffer(ideFileLimit()); err != nil {
		t.Fatal(err)
	}
	run(" file 1")
	buffer, err := (ideDiskFile{}).openBuffer(ideFileLimit())
	if err != nil || !buffer.insert(strings.Repeat("x", 1024), 80, false) || buffer.insert("x", 80, false) {
		t.Fatal("edit buffer limit", err)
	}
	run(" folder_entries 1")
	dir := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(dir+"/"+name, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	listing, err := readIDEDirectory(t.Context(), dir, false)
	if err != nil || !listing.limited || len(listing.entries) != 2 || !listing.entries[0].parent {
		t.Fatal("directory limit", err)
	}
	run(" csv_rows 1")
	if _, err := parseIDETable(t.Context(), "a\nb"); err == nil {
		t.Fatal("CSV cap")
	}
	run(" copy 1")
	for _, low := range []bool{false, true} {
		sel, err := tools.CollectTextSelection(t.Context(), t.TempDir(), []string{path}, func(string) bool { return true }, low, false)
		if err != nil || !sel.Limited {
			t.Fatal("copy", err)
		}
	}
	run(" reset")
	if len(config.LoadGlobalSettings().IDELimits) != 0 || ideFileLimit() != 512<<10 {
		t.Fatal("reset")
	}
	for _, spec := range limitSpecs {
		if v := uiText(limitLabels[spec.Key]); v == "" || strings.HasPrefix(v, "ide_limit_") {
			t.Fatal(spec.Key)
		}
	}
}

func TestIDETerminalCustomScrollback(t *testing.T) {
	term := &ideTerminal{rowLimit: 2, lineLimit: 1}
	for _, r := range "abcd" {
		term.print(r)
	}
	if term.count != 2 || term.lines[term.first] != "b" || string(term.current) != "d" {
		t.Fatal(term.lines)
	}
}
