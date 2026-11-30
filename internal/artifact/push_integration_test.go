// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build integration

package artifact

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPush_integration(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not found on PATH: skipping registry integration test")
	}

	out, err := exec.Command("docker", "run", "-d", "--rm", "-p", "127.0.0.1:0:5000", "registry:2").Output()
	if err != nil {
		t.Fatalf("start registry: %v", err)
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = exec.Command("docker", "stop", id).Run() })

	portOut, err := exec.Command("docker", "port", id, "5000").Output()
	if err != nil {
		t.Fatalf("docker port: %v", err)
	}
	// Output looks like "127.0.0.1:49153" (possibly several lines).
	line := strings.Fields(string(portOut))[0]
	port := line[strings.LastIndex(line, ":")+1:]
	base := "localhost:" + port

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte("resources: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ref := base + "/jazo/platform-core:test"

	var digest string
	deadline := time.Now().Add(20 * time.Second)
	for {
		digest, err = Push(ctx, dir, ref, Meta{Source: "jazo-cli", Revision: "test"}, nil)
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond) // registry may still be starting
	}
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if !strings.HasPrefix(digest, ref[:strings.LastIndex(ref, ":")]+"@sha256:") {
		t.Errorf("digest = %q, want <repo>@sha256:...", digest)
	}

	resp, err := http.Get("http://" + base + "/v2/jazo/platform-core/tags/list")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var tags struct{ Tags []string }
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tag := range tags.Tags {
		found = found || tag == "test"
	}
	if !found {
		t.Errorf("tags = %v, want to contain %q", tags.Tags, "test")
	}
}
