//go:build linux && 386

/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package main

import (
	"errors"
	"sync"
	_ "unsafe"
)

//go:linkname osCheckPidfdOnce os.checkPidfdOnce
var osCheckPidfdOnce func() error

func init() {
	errNoPidfd := errors.New("pidfd disabled on iSH")
	osCheckPidfdOnce = sync.OnceValue(func() error {
		return errNoPidfd
	})
}
