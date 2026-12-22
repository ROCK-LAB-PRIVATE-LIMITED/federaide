package contractor

import (
	"strings"
	"testing"
	"time"
)

func TestDirectContractorApprovalsUseDefaultOrConfiguredLine(t *testing.T) {
	for _, test := range []struct {
		mode, format, configured, expected string
	}{
		{"literal-text", "text", "", "y"},
		{"literal-json", "json", "", "y"},
		{"literal-json", "json", "yes", "yes"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			profile := helperProfile(t, test.mode, test.format, test.expected, "{prompt}")
			profile.ApprovalReply = test.configured
			var manager Manager
			job, err := manager.StartWithFallback(t.Context(), profile, Owner{}, t.TempDir(), "task", true, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			defer job.Stop()
			var pending Snapshot
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				pending = job.Wait(t.Context(), 50*time.Millisecond)
				if strings.Contains(pending.Diagnostic, "[y/N]") {
					break
				}
			}
			if pending.Request != nil || !pending.CanInput || !strings.Contains(pending.Diagnostic, "[y/N]") {
				t.Fatalf("expected visible output without a detected request: %+v", pending)
			}
			if err := job.ApproveLine(); err != nil {
				t.Fatal(err)
			}
			if result := job.Wait(t.Context(), 5*time.Second); result.State != "completed" {
				t.Fatalf("approval did not reach the process: %+v", result)
			}
			if got := job.Snapshot().Output; !strings.Contains(got, "finished") || strings.Contains(got, "Proceed") {
				t.Fatalf("wrong result: %q", got)
			}
		})
	}
}

func TestDirectContractorStdinTaskStillEndsAtEOF(t *testing.T) {
	var manager Manager
	job, err := manager.StartWithFallback(t.Context(), helperProfile(t, "stdin-eof", "text"), Owner{},
		t.TempDir(), "task", false, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Stop()
	if result := job.Wait(t.Context(), 5*time.Second); result.State != "completed" {
		t.Fatalf("stdin task did not complete: %+v", result)
	}
}
