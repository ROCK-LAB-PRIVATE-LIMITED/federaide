package contractor

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/rock-lab/fedlite/internal/i18n"
)

// ApprovalPreview summarizes the request for display. The harness still
// receives the decision for the original request ID.
func ApprovalPreview(prompt string) string {
	method, payload, ok := strings.Cut(prompt, "\n")
	var data struct {
		Reason, Cwd, GrantRoot, FilePath, Path                     string
		Command                                                    json.RawMessage
		Permissions, NetworkApprovalContext, AdditionalPermissions json.RawMessage
		ServerName, Message, URL                                   string
	}
	if !ok || json.Unmarshal([]byte(payload), &data) != nil {
		return approvalExcerpt(prompt, 5, 700)
	}
	command := approvalCommand(data.Command)
	if method == "item/commandExecution/requestApproval" || method == "execCommandApproval" {
		if name, bytes, ok := literalFileWrite(command); ok && !hasApprovalData(data.NetworkApprovalContext) && !hasApprovalData(data.AdditionalPermissions) {
			preview := i18n.Tf("contractor_approval_write", "Write file · %s\n%d bytes", approvalExcerpt(name, 1, 260), bytes)
			if data.Cwd != "" && !path.IsAbs(name) {
				preview += "\n" + i18n.Tf("contractor_approval_folder", "Folder · %s", approvalExcerpt(data.Cwd, 1, 180))
			}
			return preview
		}
	}
	var rows []string
	switch method {
	case "item/commandExecution/requestApproval", "execCommandApproval", "Bash":
		rows = append(rows, i18n.T("contractor_approval_command", "Run command"))
	case "item/fileChange/requestApproval", "applyPatchApproval", "Write", "Edit", "MultiEdit", "NotebookEdit":
		rows = append(rows, i18n.T("contractor_approval_files", "Apply file changes"))
		if data.FilePath != "" {
			rows = append(rows, approvalExcerpt(data.FilePath, 1, 240))
		}
	case "Read":
		rows = append(rows, i18n.T("contractor_approval_read", "Read file"))
		if data.FilePath != "" {
			rows = append(rows, approvalExcerpt(data.FilePath, 1, 240))
		}
	case "WebFetch", "WebSearch":
		rows = append(rows, i18n.T("contractor_approval_web", "Web access"))
		if data.URL != "" {
			rows = append(rows, approvalExcerpt(data.URL, 1, 240))
		}
	case "item/permissions/requestApproval":
		rows = append(rows, i18n.T("contractor_approval_permissions", "Grant permissions for this turn"))
	default:
		return approvalExcerpt(prompt, 5, 700)
	}
	for _, extra := range []json.RawMessage{data.NetworkApprovalContext, data.AdditionalPermissions, data.Permissions} {
		if hasApprovalData(extra) {
			rows = append(rows, approvalExcerpt(string(extra), 1, 240))
		}
	}
	if command != "" {
		rows = append(rows, approvalExcerpt(command, 1, 160))
	}
	if data.Cwd != "" {
		rows = append(rows, i18n.Tf("contractor_approval_folder", "Folder · %s", approvalExcerpt(data.Cwd, 1, 180)))
	}
	if data.GrantRoot != "" {
		rows = append(rows, i18n.Tf("contractor_approval_root", "Write access · %s", approvalExcerpt(data.GrantRoot, 1, 180)))
	}
	if data.Reason != "" {
		rows = append(rows, approvalExcerpt(data.Reason, 1, 160))
	}
	return strings.Join(rows, "\n")
}

func hasApprovalData(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

func approvalCommand(raw json.RawMessage) string {
	var command string
	if json.Unmarshal(raw, &command) == nil {
		return command
	}
	var argv []string
	if json.Unmarshal(raw, &argv) == nil {
		if len(argv) == 3 && (path.Base(argv[0]) == "bash" || path.Base(argv[0]) == "sh") && (argv[1] == "-c" || argv[1] == "-lc") {
			return argv[2]
		}
		return fmt.Sprint(argv)
	}
	return ""
}

var shellScriptDisplay = regexp.MustCompile(`^(?:(?:/[^\s]+)*/)?(?:bash|sh) -l?c (")`)
var literalWriteHeader = regexp.MustCompile(`^cat >[ 	]*([A-Za-z0-9_./-]+)[ 	]+<<[ 	]*'([A-Za-z0-9_]+)'$`)

// Only use file-write wording for a literal heredoc that is the last
// operation. Everything else is previewed as a shell command.
func literalFileWrite(command string) (path string, size int, ok bool) {
	if indices := shellScriptDisplay.FindStringSubmatchIndex(command); indices != nil {
		script, err := strconv.Unquote(command[indices[2]:])
		if err != nil {
			return "", 0, false
		}
		command = script
	}
	script := strings.TrimSuffix(command, "\n")
	script = strings.TrimPrefix(script, "set -o noclobber\n")
	header, body, hasBody := strings.Cut(script, "\n")
	fields := literalWriteHeader.FindStringSubmatch(header)
	if !hasBody || len(fields) != 3 {
		return "", 0, false
	}
	// A preceding marker could end the heredoc and introduce commands.
	window := "\n" + body + "\n"
	marker := "\n" + fields[2] + "\n"
	end := strings.Index(window, marker)
	if end < 0 || end+len(marker) != len(window) {
		return "", 0, false
	}
	return fields[1], end, true
}

func approvalExcerpt(value string, lines, chars int) string {
	value = SafeText(value)
	cut := value
	for range lines {
		_, rest, ok := strings.Cut(cut, "\n")
		if !ok {
			cut = ""
			break
		}
		cut = rest
	}
	shortened := cut != ""
	if shortened {
		value = strings.TrimRight(value[:len(value)-len(cut)], "\n")
	}
	for offset := range value {
		if chars == 0 {
			return value[:offset] + "…"
		}
		chars--
	}
	if shortened {
		return value + "…"
	}
	return value
}
