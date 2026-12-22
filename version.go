// Package fedlite exposes the release version embedded in each binary.
package fedlite

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var versionFile string

func Version() string { return strings.TrimSpace(versionFile) }
