package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScheduledTextFileRejectsWorkspaceEscapes(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(dir, "workspace")
	team := filepath.Join(dir, "team")
	for _, path := range []string{workspace, team} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	private := filepath.Join(team, "secret.txt")
	if err := os.WriteFile(private, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Paths{activeTeamDir: team, workspaceDir: workspace}
	content := "daily report"
	if _, err := p.ScheduledTextFile("report.txt", &content); err != nil {
		t.Fatal(err)
	}
	if got, err := p.ScheduledTextFile("report.txt", nil); err != nil || got != content {
		t.Fatalf("reading approved file: %q, %v", got, err)
	}
	escapes := []string{private, filepath.Join("..", "team", "secret.txt")}
	if err := os.Symlink(team, filepath.Join(workspace, "private")); err == nil {
		escapes = append(escapes, filepath.Join("private", "secret.txt"))
	} else {
		t.Logf("symlink setup unavailable: %v", err)
	}
	for _, escape := range escapes {
		if _, err := p.ScheduledTextFile(escape, nil); err == nil {
			t.Errorf("read escaped through %q", escape)
		}
		if _, err := p.ScheduledTextFile(escape, &content); err == nil {
			t.Errorf("write escaped through %q", escape)
		}
	}
	if got, err := os.ReadFile(private); err != nil || string(got) != "original" {
		t.Fatalf("protected file changed: %q, %v", got, err)
	}
	p.SetWorkspaceDir(dir)
	if _, err := p.ScheduledTextFile(filepath.Join("team", "secret.txt"), nil); err == nil {
		t.Fatal("accepted a workspace containing private team state")
	}
}

func TestScheduledTextFileLimitsSizeAndReplacesHardLinks(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	external := t.TempDir()
	p := &Paths{activeTeamDir: external, workspaceDir: workspace}
	large := strings.Repeat("a", scheduledTextLimit+1)
	if _, err := p.ScheduledTextFile("large.txt", &large); err == nil {
		t.Fatal("oversized write succeeded")
	}
	target := filepath.Join(external, "keep.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, filepath.Join(workspace, "report.txt")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	content := "replacement"
	if _, err := p.ScheduledTextFile("report.txt", &content); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "keep" {
		t.Fatalf("overwriting an approved filename changed the external link: %q, %v", got, err)
	}
}

func TestScheduledTextFileRejectsReplacedWorkspace(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(dir, "workspace")
	outside := t.TempDir()
	if err := os.Symlink(outside, workspace); err != nil {
		t.Skipf("symlink setup unavailable: %v", err)
	}
	p := &Paths{activeTeamDir: t.TempDir(), workspaceDir: workspace}
	content := "must not be written"
	if _, err := p.ScheduledTextFile("escaped.txt", &content); err == nil {
		t.Fatal("accepted a workspace path redirected through a symbolic link")
	}
}

func TestScheduledPDFStaysInWorkspace(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &Paths{activeTeamDir: t.TempDir(), workspaceDir: workspace}
	pdf := []byte("%PDF-1.7\nfixture\n%%EOF")
	if _, err := p.SaveScheduledPDF("report.pdf", pdf); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "report.pdf")); err != nil || string(data) != string(pdf) {
		t.Fatalf("PDF bytes were not saved: %q, %v", data, err)
	}
	for _, path := range []string{"../outside.pdf", "report.txt", filepath.Join(t.TempDir(), "report.pdf")} {
		if _, err := p.SaveScheduledPDF(path, pdf); err == nil {
			t.Errorf("accepted an invalid PDF output: %q", path)
		}
	}
	if _, err := p.SaveScheduledPDF("wrong.pdf", []byte("not a PDF")); err == nil {
		t.Fatal("invalid PDF data was accepted")
	}
}
