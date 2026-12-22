package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/rock-lab/fedlite/internal/i18n"
)

func mcpTeamChanged() error {
	return errors.New(i18n.T("active_team_changed_run_the_command_again", "The active team changed. Run the command again."))
}

// PrepareImport accepts a vendor's mcpServers example or a map of named
// servers. It returns only the servers to review and never loads team data.
func PrepareImport(input string) (string, error) {
	text := strings.TrimSpace(input)
	if text == "" {
		return "", errors.New(i18n.T("mcp_setup_empty", "Paste an MCP server example first."))
	}
	// Accept a single fenced snippet as commonly copied from documentation.
	if first, body, found := strings.Cut(text, "\n"); found && (first == "```json" || first == "```") && strings.HasSuffix(body, "\n```") {
		text = strings.TrimSuffix(body, "\n```")
	}
	if err := checkImportJSON(text); err != nil {
		return "", fmt.Errorf(i18n.T("mcp_setup_invalid_json", "Invalid snippet JSON: %w"), err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &entries); err != nil {
		return "", errors.New(i18n.T("mcp_config_must_be_a_json_object", "MCP config must be a JSON object"))
	}
	wrapped, exists := entries["mcpServers"]
	if !exists {
		wrapped, exists = entries["servers"] // VS Code
	}
	if exists {
		entries = nil
		if err := json.Unmarshal(wrapped, &entries); err != nil {
			return "", errors.New(i18n.T("mcp_setup_servers_object", "mcpServers must be an object of named servers."))
		}
	}
	if len(entries) == 0 {
		return "", errors.New(i18n.T("mcp_setup_no_servers", "The snippet contains no named MCP servers."))
	}
	for name, raw := range entries {
		if err := validateImportServer(name, raw); err != nil {
			return "", err
		}
	}
	return formatImportJSON(map[string]any{"mcpServers": entries})
}

func checkImportJSON(text string) error {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var visit func(int) error
	visit = func(depth int) error {
		if depth > 64 {
			return errors.New(i18n.T("mcp_setup_json_depth", "The JSON snippet is nested too deeply."))
		}
		token, err := dec.Token()
		if err != nil {
			return err
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]bool)
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				name := key.(string)
				if seen[name] {
					return fmt.Errorf(i18n.T("mcp_setup_duplicate_key", "Duplicate JSON key %q."), name)
				}
				seen[name] = true
				if err := visit(depth + 1); err != nil {
					return err
				}
			}
		case json.Delim('['):
			for dec.More() {
				if err := visit(depth + 1); err != nil {
					return err
				}
			}
		default:
			return nil
		}
		_, err = dec.Token()
		return err
	}
	if err := visit(0); err != nil {
		return err
	}
	if !json.Valid([]byte(text)) {
		return errors.New(i18n.T("mcp_setup_json_document", "Paste exactly one complete JSON object."))
	}
	return nil
}

func validateImportServer(name string, raw json.RawMessage) error {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, "\r\n\t\x00") {
		return fmt.Errorf(i18n.T("mcp_setup_invalid_name", "Invalid MCP server name %q."), name)
	}
	var server *ServerConfig
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&server); err != nil {
		return fmt.Errorf(i18n.T("mcp_setup_server_schema", "Server %q has an invalid or unsupported setting: %w"), name, err)
	}
	if server == nil {
		return fmt.Errorf(i18n.T("mcp_setup_invalid_server", "Server %q must be an object with a command or URL."), name)
	}
	command, address := strings.TrimSpace(server.Command), strings.TrimSpace(server.URL)
	if (command == "") == (address == "") {
		return fmt.Errorf(i18n.T("mcp_setup_transport", "Server %q needs exactly one of a command or URL."), name)
	}
	switch strings.ToLower(server.Type) {
	case "":
	case "stdio":
		if command == "" {
			return fmt.Errorf(i18n.T("mcp_setup_transport_mismatch", "Server %q has a transport that does not match its command or URL."), name)
		}
	case "sse", "http", "streamable-http", "streamablehttp":
		if address == "" {
			return fmt.Errorf(i18n.T("mcp_setup_transport_mismatch", "Server %q has a transport that does not match its command or URL."), name)
		}
	default:
		return fmt.Errorf(i18n.T("mcp_setup_unsupported_transport", "Server %q has an unsupported transport type."), name)
	}
	if address != "" {
		u, err := url.Parse(address)
		if err != nil || address != server.URL || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf(i18n.T("mcp_setup_invalid_url", "Server %q needs a valid HTTP or HTTPS URL without embedded credentials or a fragment."), name)
		}
	} else if strings.ContainsAny(server.Command, "\r\n\x00") {
		return fmt.Errorf(i18n.T("mcp_setup_invalid_command", "Server %q has an invalid executable name."), name)
	}
	return nil
}

func formatImportJSON(doc any) (string, error) {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(doc); err != nil {
		return "", err
	}
	return out.String(), nil
}

// AddServers merges into the latest saved config. Existing server names are
// never overwritten by this operation, even if the config changed at review.
func (m *Manager) AddServers(ctx context.Context, teamDir, snippet string) (string, error) {
	prepared, err := PrepareImport(snippet)
	if err != nil {
		return "", err
	}
	var added struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(prepared), &added); err != nil {
		return "", err
	}
	m.configMu.Lock()
	defer m.configMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if m.paths.TeamDir() != teamDir {
		return "", mcpTeamChanged()
	}
	raw, err := m.loadConfigRawLocked(teamDir)
	if err != nil {
		return "", err
	}
	updated, err := mergeServers(raw, added.Servers)
	if err != nil {
		return "", err
	}
	if _, err := parseConfig(updated); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if m.paths.TeamDir() != teamDir {
		return "", mcpTeamChanged()
	}
	if err := m.saveConfigRawLocked(teamDir, updated); err != nil {
		return "", err
	}
	return updated, nil
}

func mergeServers(raw string, added map[string]json.RawMessage) (string, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", err
	}
	if doc == nil {
		return "", errors.New(i18n.T("mcp_config_must_be_a_json_object", "MCP config must be a JSON object"))
	}
	var servers map[string]json.RawMessage
	if data, ok := doc["mcpServers"]; ok {
		if err := json.Unmarshal(data, &servers); err != nil {
			return "", err
		}
	}
	if servers == nil {
		servers = make(map[string]json.RawMessage)
	}
	for name, entry := range added {
		for existing := range servers {
			if strings.EqualFold(existing, name) {
				return "", fmt.Errorf(i18n.T("mcp_setup_name_exists", "Server %q already exists. Rename the new entry or edit the existing server in the JSON tab."), name)
			}
		}
		servers[name] = entry
	}
	encoded, err := json.Marshal(servers)
	if err != nil {
		return "", err
	}
	doc["mcpServers"] = encoded
	return formatImportJSON(doc)
}
