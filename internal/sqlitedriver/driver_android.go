//go:build android && cgo

package sqlitedriver

import _ "github.com/mattn/go-sqlite3"

// Use SQLite through Android's libc. The generated Linux driver can make
// legacy syscalls that Android's application sandbox rejects.
const Name = "sqlite3"
