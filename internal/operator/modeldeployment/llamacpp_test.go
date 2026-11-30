// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jazo.ai/platform/internal/operator/modeldeployment"
)

// runFetch runs FetchScript as the init container does, with a stub curl that
// records its call and writes payload. It returns the work directory, stderr
// and the exit error.
func runFetch(t *testing.T, allowInternet, cached, payload string) (dir, stderr string, err error) {
	t.Helper()
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum not installed")
	}
	dir = t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\ntouch \"" + filepath.Join(dir, "curl-called") + "\"\n" +
		"while [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then printf %s '" + payload + "' > \"$2\"; fi; shift; done\n"
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "model.gguf")
	if cached != "" {
		if err := os.WriteFile(file, []byte(cached), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256([]byte("weights"))
	cmd := exec.Command("/bin/sh", "-ec", modeldeployment.FetchScript)
	cmd.Env = []string{
		"PATH=" + bin + ":" + os.Getenv("PATH"),
		"MODEL_URL=https://example.invalid/model.gguf",
		"MODEL_SHA256=" + hex.EncodeToString(sum[:]),
		"MODEL_FILE=" + file,
		"JAZO_ALLOW_INTERNET=" + allowInternet,
	}
	var errBuf strings.Builder
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return dir, errBuf.String(), err
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// The init script keeps the J1 semantics: a valid cached file is used
// offline, nothing is downloaded unless JAZO_ALLOW_INTERNET is "true", and a
// download with a wrong checksum is discarded.
func TestFetchScriptHonoursAllowInternet(t *testing.T) {
	t.Run("offline without cache", func(t *testing.T) {
		dir, stderr, err := runFetch(t, "false", "", "weights")
		if err == nil || exists(filepath.Join(dir, "curl-called")) {
			t.Fatalf("exit err = %v, curl called = %v; want a failure without download", err, exists(filepath.Join(dir, "curl-called")))
		}
		if !strings.Contains(stderr, "allowInternet est désactivé") {
			t.Errorf("stderr = %q, want the offline refusal", stderr)
		}
	})
	t.Run("offline with valid cache", func(t *testing.T) {
		dir, _, err := runFetch(t, "false", "weights", "")
		if err != nil || exists(filepath.Join(dir, "curl-called")) {
			t.Fatalf("exit err = %v, curl called = %v; want success from the cache", err, exists(filepath.Join(dir, "curl-called")))
		}
	})
	t.Run("online download", func(t *testing.T) {
		dir, _, err := runFetch(t, "true", "", "weights")
		if err != nil || !exists(filepath.Join(dir, "model.gguf")) || exists(filepath.Join(dir, "model.gguf.part")) {
			t.Fatalf("exit err = %v; want the verified file in place", err)
		}
	})
	t.Run("online bad checksum", func(t *testing.T) {
		dir, _, err := runFetch(t, "true", "", "tampered")
		if err == nil || exists(filepath.Join(dir, "model.gguf")) || exists(filepath.Join(dir, "model.gguf.part")) {
			t.Fatalf("exit err = %v; want a failure leaving no file", err)
		}
	})
}
