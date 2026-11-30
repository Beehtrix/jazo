// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package platform embeds the platform-core GitOps manifests.
package platform

import "embed"

// PlatformCore holds the embedded platform-core tree (dotfiles included).
//
//go:embed all:platform-core
var PlatformCore embed.FS
