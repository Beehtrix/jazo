// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package apiimage embeds the Linux binaries of jazo-api so that `jazo
// install` can assemble its image (internal/opimage). It imports nothing from
// the removable API/console part: it is one of the few contact points of ADR 0011.
package apiimage

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
)

// bin holds the cross-compiled jazo-api binaries written by `make build-api`
// (gitignored; only .gitkeep is committed, so builds work without them).
//
//go:embed all:bin
var bin embed.FS

// Binary returns the embedded jazo-api binary for linux/<arch>.
func Binary(arch string) ([]byte, error) {
	b, err := bin.ReadFile("bin/jazo-api-linux-" + arch)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(b) == 0) {
		return nil, fmt.Errorf("jazo-api binary for linux/%s is not embedded: run make build-api", arch)
	}
	return b, err
}
