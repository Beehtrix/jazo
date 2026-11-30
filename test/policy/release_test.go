// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The delivery chain of ADR 0014 (decisions D51 to D57): archives are built,
// signed and checked on a workstation, never by a workflow.

// TestRelease_makefileTargets pins the three targets of the delivery chain to
// their scripts.
func TestRelease_makefileTargets(t *testing.T) {
	root := repoRoot(t)
	for target, script := range map[string]string{
		"release":      "scripts/release.sh",
		"test-release": "scripts/release-check.sh",
	} {
		_, recipe := makeRule(t, target)
		if len(recipe) != 1 || strings.TrimPrefix(recipe[0], "@") != script {
			t.Errorf("Makefile %s: recipe %q, want %s alone", target, recipe, script)
		}
		info, err := os.Stat(filepath.Join(root, script))
		if err != nil {
			t.Errorf("%s: %v", script, err)
			continue
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("%s: not executable (mode %v)", script, info.Mode().Perm())
		}
		data, err := os.ReadFile(filepath.Join(root, script))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "\nset -euo pipefail\n") {
			t.Errorf("%s: want set -euo pipefail", script)
		}
	}

	_, recipe := makeRule(t, "release-key")
	text := strings.Join(recipe, "\n")
	for _, want := range []string{"-t ed25519", "-N ''", "chmod 600", `release@jazo.ai namespaces="jazo-release"`} {
		if !strings.Contains(text, want) {
			t.Errorf("Makefile release-key: recipe without %q", want)
		}
	}
	// An existing key is kept: a second key would orphan every release
	// already handed to a client.
	if !strings.Contains(text, `test -f "$(RELEASE_KEY)" ||`) {
		t.Error(`Makefile release-key: the key must be generated only when absent (test -f "$(RELEASE_KEY)" || …)`)
	}

	makefile, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	var phony []string
	for _, l := range strings.Split(string(makefile), "\n") {
		if p, ok := strings.CutPrefix(l, ".PHONY:"); ok {
			phony = append(phony, strings.Fields(p)...)
		}
	}
	for _, target := range []string{"release", "release-key", "test-release"} {
		if !slices.Contains(phony, target) {
			t.Errorf("Makefile: %s is not .PHONY", target)
		}
	}
	if !strings.Contains(string(makefile), "\nRELEASE_KEY ?= $(HOME)/.jazo/release/signing-key\n") {
		t.Error("Makefile: want RELEASE_KEY ?= $(HOME)/.jazo/release/signing-key (the private key stays out of the repository)")
	}
}

// TestRelease_notInCI keeps the delivery chain out of the workflows: four
// binaries of 180 MB each on a quota of 2,000 minutes, and publishing is an
// outward action left to a person (D55, D57).
func TestRelease_notInCI(t *testing.T) {
	dir := filepath.Join(repoRoot(t), ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	forbidden := regexp.MustCompile(`make\s+(\S+\s+)*(release|release-key|test-release)\b|scripts/release|softprops/action-gh-release|gh\s+release\b`)
	checked := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for i, l := range strings.Split(string(data), "\n") {
			if m := forbidden.FindString(l); m != "" {
				t.Errorf(".github/workflows/%s:%d: %q: the delivery chain does not run in CI", e.Name(), i+1, m)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no workflow checked")
	}
}

// TestRelease_gitignoreDist keeps the archives out of git.
func TestRelease_gitignoreDist(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Split(string(data), "\n"), "dist/") {
		t.Error(".gitignore: want the line dist/ (output of make release)")
	}
}
