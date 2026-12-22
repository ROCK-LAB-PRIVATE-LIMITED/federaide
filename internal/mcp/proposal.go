package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

// Proposal holds only the user-reviewable change. A deletion also carries the
// private version of that entry, so approval cannot delete a replacement.
type Proposal struct {
	name, addition string
	original       [sha256.Size]byte
}

func (p Proposal) Draft() string { return p.addition }

func PrepareAddition(name, example string) (Proposal, error) {
	prepared, err := PrepareImport(example)
	if err != nil {
		return Proposal{}, err
	}
	var doc ServersFile
	if err := json.Unmarshal([]byte(prepared), &doc); err != nil {
		return Proposal{}, err
	}
	server, ok := doc.MCPServers[name]
	if !ok || len(doc.MCPServers) != 1 || !proposalServerHasNoCredentials(server) {
		return Proposal{}, errors.New(i18n.T("mcp_proposal_invalid", "Provide one named MCP server and a credential-free example."))
	}
	server.Disabled = true
	draft, err := formatImportJSON(ServersFile{MCPServers: map[string]ServerConfig{name: server}})
	return Proposal{name: name, addition: draft}, err
}

func proposalServerHasNoCredentials(server ServerConfig) bool {
	u, _ := url.Parse(server.URL)
	if u != nil && u.RawQuery != "" {
		return false
	}
	for _, values := range []map[string]string{server.Env, server.Headers} {
		for _, value := range values {
			if strings.TrimSpace(value) != "" {
				return false
			}
		}
	}
	return true
}

func (m *Manager) PrepareDeletion(teamDir, name string) (Proposal, error) {
	if m.keystore.NeedsUnlock() {
		return Proposal{}, config.ErrKeystoreLocked
	}
	m.configMu.Lock()
	defer m.configMu.Unlock()
	if m.paths.TeamDir() != teamDir {
		return Proposal{}, mcpTeamChanged()
	}
	_, servers, err := m.loadProposalDocument(teamDir)
	if err != nil {
		return Proposal{}, err
	}
	if original, ok := servers[name]; ok {
		return Proposal{name: name, original: sha256.Sum256(original)}, nil
	}
	return Proposal{}, errProposalChanged()
}

func (m *Manager) ApplyProposal(ctx context.Context, teamDir string, draft Proposal) error {
	if m.keystore.NeedsUnlock() {
		return config.ErrKeystoreLocked
	}
	if draft.addition != "" {
		_, err := m.AddServers(ctx, teamDir, draft.addition)
		return err
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.configMu.Lock()
	defer m.configMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if draft.name == "" {
		return errProposalChanged()
	}
	if m.paths.TeamDir() != teamDir {
		return mcpTeamChanged()
	}
	doc, servers, err := m.loadProposalDocument(teamDir)
	if err != nil {
		return err
	}
	if sha256.Sum256(servers[draft.name]) != draft.original {
		return errProposalChanged()
	}
	delete(servers, draft.name)
	doc["mcpServers"], err = json.Marshal(servers)
	if err != nil {
		return err
	}
	updated, err := formatImportJSON(doc)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.paths.TeamDir() != teamDir {
		return mcpTeamChanged()
	}
	if err := m.saveConfigRawLocked(teamDir, updated); err != nil {
		return err
	}
	m.removeProposalServer(teamDir, draft.name)
	return nil
}

func errProposalChanged() error {
	return errors.New(i18n.T("mcp_proposal_changed", "The requested MCP entry is missing or changed. Start a new proposal."))
}

func (m *Manager) loadProposalDocument(teamDir string) (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	raw, err := m.loadConfigRawLocked(teamDir)
	if err != nil {
		return nil, nil, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, nil, err
	}
	var servers map[string]json.RawMessage
	if data := doc["mcpServers"]; len(data) > 0 {
		if err := json.Unmarshal(data, &servers); err != nil {
			return nil, nil, err
		}
	}
	return doc, servers, nil
}

func (m *Manager) removeProposalServer(teamDir, name string) {
	m.mu.Lock()
	if m.teamDir != teamDir {
		m.mu.Unlock()
		return
	}
	session := m.sessions[name]
	delete(m.sessions, name)
	m.servers = slices.DeleteFunc(m.servers, func(server string) bool { return server == name })
	m.order = slices.DeleteFunc(m.order, func(id string) bool {
		if m.tools[id].ServerName == name {
			delete(m.tools, id)
			return true
		}
		return false
	})
	m.mu.Unlock()
	if session != nil {
		_ = session.Close()
	}
}
