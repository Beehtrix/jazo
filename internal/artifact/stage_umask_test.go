// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build unix

package artifact

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/fstest"
)

// The modes of the staged tree go into the artifact, hence into its digest:
// they must not follow the umask of whoever runs jazo. Found by the client
// acceptance of November 2026: an install under umask 077 followed by an
// upgrade under umask 022 pushed the same content under another digest, and
// jazo upgrade rolled the platform again instead of saying "déjà à jour".
func TestStage_modesIgnoreUmask(t *testing.T) {
	src := fstest.MapFS{
		"core/a.yaml":     {Data: []byte("a: 1\n")},
		"core/sub/b.yaml": {Data: []byte("b: 2\n")},
	}
	modes := func(umask int) map[string]fs.FileMode {
		t.Helper()
		prev := syscall.Umask(umask)
		defer syscall.Umask(prev)
		dst := t.TempDir()
		if _, err := Stage(src, "core", dst); err != nil {
			t.Fatal(err)
		}
		got := map[string]fs.FileMode{}
		for _, p := range []string{"a.yaml", "sub", "sub/b.yaml"} {
			info, err := os.Stat(filepath.Join(dst, p))
			if err != nil {
				t.Fatal(err)
			}
			got[p] = info.Mode().Perm()
		}
		return got
	}
	want := map[string]fs.FileMode{"a.yaml": 0o644, "sub": 0o755, "sub/b.yaml": 0o644}
	for _, umask := range []int{0o022, 0o077, 0o002} {
		got := modes(umask)
		for p, w := range want {
			if got[p] != w {
				t.Errorf("umask %04o: %s has mode %04o, want %04o", umask, p, got[p], w)
			}
		}
	}
}
