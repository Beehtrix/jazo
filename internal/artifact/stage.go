// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package artifact stages the platform-core tree and pushes it as a Flux OCI artifact.
package artifact

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// Modes of the staged tree. They are set explicitly, whatever the umask of
// the process: Push records them in the artifact, so a mode that followed
// the umask would change the digest of the same content from one shell to
// the next, and jazo upgrade would roll a platform that is up to date.
const (
	stagedDirMode  fs.FileMode = 0o755
	stagedFileMode fs.FileMode = 0o644
)

// Stage copies the subtree root of src into dst and returns the number of files copied.
// Use root "." when src already is the tree (for example os.DirFS(dir)).
// Directories get mode 0755 and files 0644 regardless of the umask; the mode
// of dst itself is left to the caller.
func Stage(src fs.FS, root string, dst string) (int, error) {
	count := 0
	err := fs.WalkDir(src, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := p
		if root != "." {
			rel = path.Clean("." + p[len(root):])
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if d.IsDir() {
			if err := os.MkdirAll(target, stagedDirMode); err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			return os.Chmod(target, stagedDirMode)
		}
		data, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, stagedFileMode); err != nil {
			return err
		}
		if err := os.Chmod(target, stagedFileMode); err != nil {
			return err
		}
		count++
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("stage %q: %w", root, err)
	}
	return count, nil
}
