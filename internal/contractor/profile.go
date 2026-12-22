package contractor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rock-lab/fedlite/internal/i18n"
)

const Prefix = "contractor_"

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

type Profile struct {
	ApprovalReply      string   `json:"approval_reply,omitempty"`
	DenialReply        string   `json:"denial_reply,omitempty"`
	ApprovalMode       string   `json:"approval_mode,omitempty"`
	ApprovalView       string   `json:"approval_view,omitempty"`
	PermissionExitCode int      `json:"permission_exit_code,omitempty"`
	Name               string   `json:"name"`
	Executable         string   `json:"executable"`
	Arguments          []string `json:"arguments"`
	Format             string   `json:"format"`
	Folder             string   `json:"folder,omitempty"`
	TimeoutSeconds     int      `json:"timeout_seconds,omitempty"`
}

func (p Profile) ToolName() string { return Prefix + p.Name }

// Harness identifies the CLI family independently of the user-defined profile name.
func (p Profile) Harness() string {
	switch p.Format {
	case "codex", "codex-app-server":
		return "codex"
	case "claude", "claude-cli", "claude-sdk":
		return "claude"
	case "hermes":
		return "hermes"
	}
	executable := strings.ToLower(filepath.Base(p.Executable))
	switch filepath.Ext(executable) {
	case ".exe", ".cmd", ".bat":
		executable = strings.TrimSuffix(executable, filepath.Ext(executable))
	}
	switch executable {
	case "codex", "claude", "hermes":
		return executable
	}
	if p.Format == "acp" {
		return "acp"
	}
	return "custom"
}

const (
	ApprovalAsk     = "ask"
	ApprovalDefer   = "defer"
	ApprovalStop    = "stop"
	ApprovalYOLO    = "yolo"
	ApprovalCompact = "compact"
	ApprovalFull    = "full"
)

func (p Profile) EffectiveApprovalMode() string {
	if p.ApprovalMode == "" {
		return ApprovalAsk
	}
	return p.ApprovalMode
}

func (p Profile) AllowsAgentApprovalInYOLO() bool {
	mode := p.EffectiveApprovalMode()
	return mode == ApprovalAsk || mode == ApprovalYOLO
}

func (p Profile) EffectiveApprovalView() string {
	if p.ApprovalView == "" {
		return ApprovalCompact
	}
	return p.ApprovalView
}

// SupportsLiteralApproval reports whether the executable can use line replies
// without interfering with a native bidirectional protocol.
func (p Profile) SupportsLiteralApproval() bool {
	switch p.Format {
	case "text", "json", "codex", "claude", "hermes", "protocol":
		return true
	}
	return false
}

func (p Profile) approvalLine(approve bool) string {
	if approve {
		if p.ApprovalReply != "" {
			return p.ApprovalReply
		}
		return "y"
	}
	if p.DenialReply != "" {
		return p.DenialReply
	}
	return "n"
}

func (p Profile) Validate() error {
	if !validName.MatchString(p.Name) || strings.TrimSpace(p.Executable) == "" || strings.ContainsRune(p.Executable, 0) {
		return errors.New(i18n.T("contractor_error_expected_a_lowercase_name_and_an_executable", "expected a lowercase name and an executable"))
	}
	switch p.Format {
	case "text", "json", "codex", "claude", "protocol", "codex-app-server", "claude-sdk", "hermes", "claude-cli", "acp":
	default:
		return errors.New(i18n.T("contractor_error_expected_text_json_codex_claude_codex_app_server_claude_sdk_or_protocol_format", "expected text, json, codex, claude, claude-cli, claude-sdk, codex-app-server, hermes, acp, or protocol format"))
	}
	switch p.EffectiveApprovalMode() {
	case ApprovalAsk, ApprovalDefer, ApprovalStop, ApprovalYOLO:
	default:
		return errors.New(i18n.T("contractor_approval_mode_invalid", "Choose ask, defer, stop, or yolo for permission requests."))
	}
	if p.ApprovalReply != "" || p.DenialReply != "" {
		if !p.SupportsLiteralApproval() || p.approvalLine(true) == p.approvalLine(false) || len(p.ApprovalReply) > 8192 || len(p.DenialReply) > 8192 ||
			strings.ContainsAny(p.ApprovalReply+p.DenialReply, "\r\n\x00") {
			return errors.New(i18n.T("contractor_custom_reply_invalid", "Set distinct single-line replies for a contractor that supports literal approvals."))
		}
	}
	switch p.EffectiveApprovalView() {
	case ApprovalCompact, ApprovalFull:
	default:
		return errors.New(i18n.T("contractor_approval_view_invalid", "Choose compact or full for approval details."))
	}
	if p.PermissionExitCode < 0 || p.PermissionExitCode > 255 {
		return errors.New(i18n.T("contractor_error_invalid_permission_exit_code", "invalid permission exit code"))
	}
	if p.TimeoutSeconds < 0 || p.TimeoutSeconds > 86400 {
		return errors.New(i18n.T("contractor_error_timeout_must_be_between_0_and_86400_seconds", "timeout must be between 0 and 86400 seconds"))
	}
	if strings.ContainsAny(p.Executable, "/\\") && !filepath.IsAbs(p.Executable) {
		return errors.New(i18n.T("contractor_error_use_an_executable_name_from_path_or_an_absolute_executable_path", "use an executable name from PATH or an absolute executable path"))
	}
	if p.Folder != "" && !filepath.IsAbs(p.Folder) {
		return errors.New(i18n.T("contractor_error_profile_folder_must_be_absolute", "profile folder must be absolute"))
	}
	for _, arg := range p.Arguments {
		if strings.ContainsRune(arg, 0) || (strings.Contains(arg, "{prompt}") && arg != "{prompt}") {
			return errors.New(i18n.T("contractor_error_the_prompt_placeholder_must_occupy_its_own_argument", "the prompt placeholder must occupy its own argument"))
		}
	}
	return nil
}

// ResolveFolder fixes the working directory before starting the executable.
// Scope is a dispatch constraint on the starting directory.
func ResolveFolder(scope, folder string) (string, error) {
	if folder == "" {
		folder = scope
	}
	if !filepath.IsAbs(folder) {
		folder = filepath.Join(scope, folder)
	}
	resolved, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", err
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New(i18n.T("contractor_error_contractor_folder_is_not_a_directory", "contractor folder is not a directory"))
	}
	if scope != "" {
		base, err := filepath.EvalSymlinks(scope)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(base, resolved)
		if err != nil || !filepath.IsLocal(rel) {
			return "", errors.New(i18n.T("contractor_error_contractor_folder_is_outside_the_approved_folder", "contractor folder is outside the approved folder"))
		}
	}
	return resolved, nil
}

func (p Profile) Fingerprint(folder string) string {
	if p.ApprovalMode == ApprovalAsk {
		p.ApprovalMode = ""
	}
	if p.ApprovalView == ApprovalCompact {
		p.ApprovalView = ""
	}
	raw, _ := json.Marshal(struct {
		Profile Profile
		Folder  string
	}{p, folder})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}
