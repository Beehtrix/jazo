// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package ui

import (
	"embed"
	"io/fs"
)

// dist holds the static export of the console, copied by `make console-build`
// (gitignored; only .gitkeep is committed, so the module builds without it).
//
//go:embed all:dist
var dist embed.FS

// Embedded returns the embedded export, and false when the console was not
// built (only dist/.gitkeep is embedded).
func Embedded() (fs.FS, bool) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, false
	}
	return sub, true
}
