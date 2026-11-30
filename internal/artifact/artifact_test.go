// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package artifact

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestStage_copiesTree(t *testing.T) {
	src := fstest.MapFS{
		"platform-core/.sops.yaml":               {Data: []byte("creation_rules: []\n")},
		"platform-core/clusters/local/flux.yaml": {Data: []byte("kind: Kustomization\n")},
		"platform-core/apps/kustomization.yaml":  {Data: []byte("resources: []\n")},
		"other/ignored.yaml":                     {Data: []byte("x")},
	}
	dst := t.TempDir()

	n, err := Stage(src, "platform-core", dst)
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if n != 3 {
		t.Fatalf("copied %d files, want 3", n)
	}
	for _, name := range []string{".sops.yaml", "clusters/local/flux.yaml", "apps/kustomization.yaml"} {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		want := src["platform-core/"+name].Data
		if string(got) != string(want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "ignored.yaml")); !os.IsNotExist(err) {
		t.Errorf("file outside root was copied (err=%v)", err)
	}
}

func TestIsLoopbackRegistry(t *testing.T) {
	tests := map[string]bool{
		"localhost:5111":         true,
		"127.0.0.1:5000":         true,
		"[::1]:5000":             true,
		"reg.localhost:5000":     true,
		"harbor.example.com":     false,
		"k3d-jazo-registry:5000": false,
		"10.0.0.5:5000":          false,
	}
	for host, want := range tests {
		if got := IsLoopbackRegistry(host); got != want {
			t.Errorf("IsLoopbackRegistry(%q) = %v, want %v", host, got, want)
		}
	}
}
