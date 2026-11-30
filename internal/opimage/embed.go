// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package opimage builds the jazo-operator container image from the Linux
// binaries embedded in the CLI and pushes it to the cluster registry, so that
// `jazo install` needs no Docker build.
package opimage

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
)

// bin holds the cross-compiled operator binaries written by `make build-operator`
// (gitignored; only .gitkeep is committed, so builds work without them).
//
//go:embed all:bin
var bin embed.FS

// Binary returns the embedded operator binary for linux/<arch>.
func Binary(arch string) ([]byte, error) {
	b, err := bin.ReadFile("bin/jazo-operator-linux-" + arch)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(b) == 0) {
		return nil, fmt.Errorf("operator binary for linux/%s is not embedded: run make build-operator", arch)
	}
	return b, err
}
