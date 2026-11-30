// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sampleReport() Report {
	return Report{
		Started: time.Date(2026, 11, 18, 13, 0, 0, 0, time.UTC), Seconds: 12.5,
		Cluster: "jazo", Profile: "local", Domain: "jazo.localhost",
		JazoVersion: "v0.3.0", PlatformCoreVersion: "v0.3.0", KubernetesVersion: "v1.35.1",
		Results: []Result{
			{Name: "state", Level: LevelOK, Detail: "état lu", Seconds: 0.01},
			{Name: "tls", Level: LevelWarn, Detail: "certificat de test", Fix: "passer tls.issuer à prod", Seconds: 0.4},
			{Name: "load-balancer", Level: LevelSkip, Detail: "profil local"},
			{Name: "api-chat", Level: LevelFail, Detail: "réponse 503", Fix: "jazo status", Seconds: 2.25},
		},
	}
}

func TestReport_OK(t *testing.T) {
	r := sampleReport()
	if r.OK() {
		t.Error("OK() = true with a failed check")
	}
	r.Results = r.Results[:3]
	if !r.OK() {
		t.Error("OK() = false with only ok, warn and skip")
	}
	if !(Report{}).OK() {
		t.Error("OK() = false on an empty report")
	}
	r.Interrupted = true
	if r.OK() {
		t.Error("OK() = true on an interrupted run")
	}
	if n := sampleReport().Failed(); n != 1 {
		t.Errorf("Failed() = %d, want 1", n)
	}
}

func TestReport_WriteJSONMode0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	// A previous, wider file must not keep its mode.
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := sampleReport().WriteJSON(path); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	for _, k := range []string{"started", "seconds", "cluster", "profile", "domain", "jazo_version", "platform_core_version", "kubernetes_version", "ok", "results"} {
		if _, found := got[k]; !found {
			t.Errorf("key %q missing in %s", k, raw)
		}
	}
	if got["ok"] != false {
		t.Errorf("ok = %v, want false", got["ok"])
	}
	first := got["results"].([]any)[0].(map[string]any)
	if first["name"] != "state" || first["level"] != "ok" || first["detail"] != "état lu" {
		t.Errorf("first result = %v", first)
	}
	if _, found := first["fix"]; found {
		t.Errorf("empty fix must be omitted: %v", first)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("temporary file left behind: %v", entries)
	}
}

func TestReport_WriteJSONMissingDirectory(t *testing.T) {
	err := sampleReport().WriteJSON(filepath.Join(t.TempDir(), "absent", "report.json"))
	if err == nil {
		t.Fatal("WriteJSON into a missing directory: want an error")
	}
}

func TestReport_PrintFrenchLabels(t *testing.T) {
	var buf bytes.Buffer
	sampleReport().Print(&buf)
	out := buf.String()
	for _, want := range []string{
		"OK      state",
		"AVERT   tls",
		"IGNORÉ  load-balancer",
		"ÉCHEC   api-chat",
		"réponse 503",
		"correction : jazo status",
		"correction : passer tls.issuer à prod",
		"4 contrôles, 1 avertissement, 1 échec, 1 ignoré",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "correction :  ") || strings.Count(out, "correction :") != 2 {
		t.Errorf("a correction line is printed only when there is one:\n%s", out)
	}
}

func TestReport_PrintPlurals(t *testing.T) {
	var buf bytes.Buffer
	Report{Results: []Result{
		{Name: "a", Level: LevelFail}, {Name: "b", Level: LevelFail},
		{Name: "c", Level: LevelWarn}, {Name: "d", Level: LevelWarn},
	}}.Print(&buf)
	if want := "4 contrôles, 2 avertissements, 2 échecs"; !strings.Contains(buf.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, buf.String())
	}
	buf.Reset()
	Report{Results: []Result{{Name: "a", Level: LevelOK}}}.Print(&buf)
	if want := "1 contrôle, 0 avertissement, 0 échec\n"; !strings.HasSuffix(buf.String(), want) {
		t.Errorf("output does not end with %q:\n%s", want, buf.String())
	}
}
