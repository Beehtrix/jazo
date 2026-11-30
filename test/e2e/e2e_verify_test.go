// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// Acceptance run (jazo verify, internal/verify): the command a client runs
// after an installation is played here against the cluster of the e2e, with
// its product round trip (--full), once the other journeys are over. It must
// accept the platform and leave no tenant behind.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// verifyRoundTrip lists the checks --full adds: each must be played, not
// skipped, for the run to prove the round trip.
var verifyRoundTrip = []string{"leftovers", "tenant-create", "key-create", "key-call", "key-revoke", "tenant-delete"}

// (v) jazo verify --full accepts the platform and cleans up after itself.
func verifyAcceptance(t *testing.T, e *productEnv) {
	path := filepath.Join(t.TempDir(), "verify.json")
	// The run lasts at most 6 min (--timeout under --full), its cleanup 2 min.
	_, err := e.jazo(t, 9*time.Minute, "verify", "--full", "--report", path)
	if err != nil {
		t.Errorf("jazo verify --full: %v", err)
	}

	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("no report: %v", readErr)
	}
	var report struct {
		OK          bool `json:"ok"`
		Interrupted bool `json:"interrupted"`
		Results     []struct {
			Name   string `json:"name"`
			Level  string `json:"level"`
			Detail string `json:"detail"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("the report is not JSON: %v", err)
	}
	if !report.OK || report.Interrupted {
		t.Errorf("report: ok %v, interrupted %v; want true and false", report.OK, report.Interrupted)
	}
	levels := map[string]string{}
	for _, r := range report.Results {
		levels[r.Name] = r.Level
		switch r.Level {
		case "fail":
			t.Errorf("check %s failed: %s", r.Name, r.Detail)
		case "warn", "skip":
			t.Logf("check %s: %s: %s", r.Name, r.Level, r.Detail)
		}
	}
	for _, name := range verifyRoundTrip {
		// leftovers may warn about a tenant another run left; the rest of
		// the round trip is played or the run proves nothing.
		if got := levels[name]; got != "ok" && (name != "leftovers" || got != "warn") {
			t.Errorf("check %s: level %q, want ok", name, got)
		}
	}

	out, err := e.jazo(t, time.Minute, "tenant", "list")
	if err != nil {
		t.Fatalf("jazo tenant list: %v", err)
	}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && strings.HasPrefix(f[0], "verify-") {
			t.Errorf("tenant %s left after jazo verify --full", f[0])
		}
	}
}
