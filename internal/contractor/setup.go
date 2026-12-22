package contractor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

type SetupPreset struct {
	Format     string   `json:"format"`
	Executable string   `json:"executable"`
	Label      string   `json:"label"`
	Arguments  []string `json:"arguments"`
}

func SetupPresets() []SetupPreset {
	return []SetupPreset{
		{"codex-app-server", "codex", "contractor_preset_codex", []string{"app-server"}},
		{"claude-cli", "claude", "contractor_preset_claude_cli", nil},
		{"acp", "hermes", "contractor_preset_hermes_acp", []string{"acp"}},
		{"claude", "claude", "contractor_preset_claude", []string{"-p", "--output-format", "json", "--permission-mode", "dontAsk"}},
		{"claude-sdk", "node", "contractor_preset_claude_sdk", nil},
		{"codex", "codex", "contractor_preset_codex_exec", []string{"exec", "--json", "-"}},
		{"hermes", "hermes", "contractor_preset_hermes", []string{"chat", "--oneshot", "--format", "stream-json", "-q", "{prompt}"}},
		{"text", "", "contractor_preset_text", nil},
		{"json", "", "contractor_preset_json", nil},
		{"protocol", "", "contractor_preset_protocol", nil},
	}
}

// TestProfile verifies the configured executable and protocol in its working directory.
func TestProfile(ctx context.Context, profile Profile, home string) error {
	const probeToken = "FEDLITE_CONTRACTOR_OK"
	folder := profile.Folder
	if folder == "" {
		folder = home
	}
	resolved, err := ResolveFolder(folder, "")
	if err != nil {
		return err
	}
	var manager Manager
	job, err := manager.Start(ctx, profile, Owner{}, resolved, fmt.Sprintf(i18n.T("contractor_probe_prompt", "This is a setup test. Reply with exactly %s without calling any tools."), probeToken), false, nil)
	if err != nil {
		return err
	}
	defer manager.Close(func(Owner, bool) bool { return true })
	result := job.Wait(ctx, 30*time.Second)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if result.State == "waiting" {
		return errors.New(i18n.T("contractor_probe_waiting", "The test requested input or approval. Check the harness settings and try again."))
	}
	if result.State != "completed" {
		if result.Diagnostic != "" {
			return fmt.Errorf("%s · %s", result.State, result.Diagnostic)
		}
		return errors.New(result.State)
	}
	if !strings.Contains(result.Output, probeToken) {
		return errors.New(i18n.T("contractor_probe_missing_response", "The contractor did not return the expected setup response."))
	}
	return nil
}
