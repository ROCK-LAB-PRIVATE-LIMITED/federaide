package mcp

import "regexp"

// SetupDraftInstructions are shared by the isolated MCP JSON helpers.
const SetupDraftInstructions = "Convert the supplied MCP installation notes into a JSON object with named definitions inside mcpServers. Use only explicitly supplied information. A local server uses command, args, and optionally env. A remote server uses url, optional type, and optional headers. When a credential is required, preserve the documented environment variable or header name with an empty string value and continue drafting the remaining setup. Omit credentials from command arguments and URLs. Never request, copy, or invent credential values. If essential noncredential setup details are unavailable, return an empty mcpServers object. Output JSON only."

var credentialValue = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:api[_ -]?key|token|password|secret|authorization|credential)["']?\s*[:=]\s*["']?[^"'}\s]|--(?:api[_-]?key|token|password|secret|authorization|credential)\b|\bbearer\s+\S|\bsk[-_][A-Za-z0-9]|-----begin|://[^\s/]+:[^\s/]+@`)

// ContainsCredentialValue checks draft inputs and outputs for credential material.
// Credential field names and empty JSON values are allowed.
func ContainsCredentialValue(text string) bool {
	return credentialValue.MatchString(text)
}
