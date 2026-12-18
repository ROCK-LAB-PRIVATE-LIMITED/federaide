package contractor

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestApprovalPreviewSummarizesLiteralReportButNotAdditionalCommands(t *testing.T) {
	script := "set -o noclobber\ncat > teapot.md <<'REPORT'\n" + strings.Repeat("private report body\n", 6000) + "REPORT"
	preview := func(command string) string {
		data, _ := json.Marshal(map[string]string{"cwd": "/work", "command": command})
		return ApprovalPreview("item/commandExecution/requestApproval\n" + string(data))
	}
	for _, command := range []string{script, "/usr/bin/bash -lc " + strconv.Quote(script)} {
		got := preview(command)
		if !strings.Contains(got, "Write file · teapot.md") || strings.Contains(got, "private report body") || len(got) > 80 {
			t.Fatalf("%q", got)
		}
	}
	for _, command := range []string{
		script + "\necho another operation",
		strings.Replace(script, "<<'REPORT'", "<<REPORT", 1),
		"cat > teapot.md <<'REPORT'\nfirst\nREPORT\necho not just a write\nREPORT",
	} {
		if got := preview(command); !strings.HasPrefix(got, "Run command") {
			t.Fatalf("misleading preview %q", got)
		}
	}
}

func TestContractorApprovalSettingsPreserveExistingDefaults(t *testing.T) {
	old := Profile{Name: "codex", Executable: "codex", Format: "codex-app-server"}
	explicit := old
	explicit.ApprovalMode, explicit.ApprovalView = ApprovalAsk, ApprovalCompact
	if old.Fingerprint("/work") != explicit.Fingerprint("/work") {
		t.Fatal("choosing existing defaults invalidated the profile")
	}
	explicit.ApprovalMode = ApprovalStop
	if old.Fingerprint("/work") == explicit.Fingerprint("/work") {
		t.Fatal("permission handling was not included in the profile pin")
	}
	explicit.ApprovalMode = "always-allow"
	if explicit.Validate() == nil {
		t.Fatal("accepted an unknown approval policy")
	}
}

func TestCodexOneShotApprovalChoices(t *testing.T) {
	options := []struct{ Label, Description string }{{Label: "Accept"}, {Label: "Decline"}, {Label: "Cancel"}}
	if yes, no := codexApprovalLabels(options); yes != "Accept" || no != "Decline" {
		t.Fatalf("%q %q", yes, no)
	}
	options = append(options, struct{ Label, Description string }{Label: "Accept for session"})
	if yes, no := codexApprovalLabels(options); yes != "" || no != "" {
		t.Fatal("session-wide approval was mapped to a single yes button")
	}
}
