// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package preflight

import (
	"context"
	"fmt"
	"os"
	"syscall"
)

const (
	// minDiskFreeBytes is what a first install needs: images, models and volumes.
	minDiskFreeBytes uint64 = 20 << 30
	// minDiskFreeRerunBytes is what a re-run needs: the existing cluster already
	// holds that data, and a re-run pulls at most the images that changed.
	minDiskFreeRerunBytes uint64 = 5 << 30
)

const diskFix = "Libérez au moins 20 Gio sur le disque contenant votre dossier personnel (5 Gio si le cluster est déjà installé)."

func diskFree(context.Context) Result {
	home, err := os.UserHomeDir()
	if err != nil {
		return Result{Name: "disk-free", Message: err.Error(), Fix: diskFix}
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(home, &st); err != nil {
		return Result{Name: "disk-free", Message: err.Error(), Fix: diskFix}
	}
	return diskResult(uint64(st.Bavail) * uint64(st.Bsize)) //nolint:unconvert // field types differ per OS
}

// diskResult judges free against the needs of a first install. Below them, the
// result still says whether a re-run on an existing cluster can go on.
func diskResult(free uint64) Result {
	gib := float64(free) / (1 << 30)
	if free < minDiskFreeBytes {
		return Result{
			Name:    "disk-free",
			Message: fmt.Sprintf("%.1f Gio libres (20 Gio requis)", gib),
			Fix:     diskFix,
			RerunOK: free >= minDiskFreeRerunBytes,
		}
	}
	return Result{Name: "disk-free", OK: true, Message: fmt.Sprintf("%.1f Gio libres", gib)}
}
