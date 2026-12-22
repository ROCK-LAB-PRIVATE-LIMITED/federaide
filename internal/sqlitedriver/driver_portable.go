//go:build !android || !cgo

package sqlitedriver

import _ "modernc.org/sqlite"

const Name = "sqlite"
