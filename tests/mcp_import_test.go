package tests

import (
	"encoding/json"
	"testing"

	"github.com/rock-lab/fedlite/internal/mcp"
)

func TestMCPImportPreservesDisabledServer(t *testing.T) {
	raw, err := mcp.PrepareImport(`{"docs":{"command":"npm","disabled":true}}`)
	if err != nil {
		t.Fatal(err)
	}
	var cfg mcp.ServersFile
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil || !cfg.MCPServers["docs"].Disabled {
		t.Fatalf("import lost disabled flag: %s (%v)", raw, err)
	}
}
