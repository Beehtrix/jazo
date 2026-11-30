// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package state

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/config"
)

func TestSaveLoad_roundtrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("JAZO_HOME", home)
	if got, want := Dir("dev"), filepath.Join(home, "clusters", "dev"); got != want {
		t.Fatalf("Dir=%q want %q", got, want)
	}
	in := &Cluster{
		Name: "dev", Profile: "local", Domain: "x.sslip.io",
		Kubeconfig: "/k", CACertPath: "/ca", AdminKeyPath: "/key",
		Endpoints:           map[string]string{"api": "https://api.x"},
		PlatformCoreVersion: "v1", InstalledAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		InstallSeconds: 42.5, Tenant: "default",
	}
	if err := Save(in); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(Dir("dev"), "cluster.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	out, err := Load("dev")
	if err != nil {
		t.Fatal(err)
	}
	if out.Name != in.Name || out.Endpoints["api"] != "https://api.x" || !out.InstalledAt.Equal(in.InstalledAt) || out.InstallSeconds != 42.5 || out.CACertPath != "/ca" || out.Tenant != "default" {
		t.Fatalf("roundtrip mismatch: %+v", out)
	}
}

// TestLoad_withoutTenant reads a state file written before the tenant field
// existed (J1).
func TestLoad_withoutTenant(t *testing.T) {
	t.Setenv("JAZO_HOME", t.TempDir())
	j1 := "name: old\nprofile: local\ndomain: x.sslip.io\nadminKeyPath: /key\n"
	if err := WriteSecretFile(filepath.Join(Dir("old"), "cluster.yaml"), []byte(j1)); err != nil {
		t.Fatal(err)
	}
	out, err := Load("old")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if out.Name != "old" || out.AdminKeyPath != "/key" || out.Tenant != "" {
		t.Fatalf("loaded %+v", out)
	}
}

func TestWriteSecretFile_mode0600(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "admin.key")
	if err := WriteSecretFile(p, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteSecretFile(p, []byte("b")); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(p))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode().Perm())
	}
	if b, _ := os.ReadFile(p); string(b) != "b" {
		t.Fatalf("content %q", b)
	}
}

// TestSaveLoad_upgradesAndConfig round-trips the upgrade history and the
// install configuration, and reads a state file written before they existed.
func TestSaveLoad_upgradesAndConfig(t *testing.T) {
	t.Setenv("JAZO_HOME", t.TempDir())
	at := time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC)
	in := &Cluster{
		Name: "dev",
		Upgrades: []UpgradeRecord{
			{From: "v0.1.0@sha256:aaa", To: "v0.2.0@sha256:bbb", At: at, Duration: 2*time.Minute + 6*time.Second},
		},
		Config: &config.Config{Name: "dev", Profile: config.ProfileLocal, Domain: "x.sslip.io", AllowInternet: false,
			Ports: config.Ports{HTTP: 9080, HTTPS: 9443}, Registry: config.Registry{Name: "reg", Port: 5222}},
	}
	if err := Save(in); err != nil {
		t.Fatal(err)
	}
	out, err := Load("dev")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Upgrades, in.Upgrades) {
		t.Errorf("Upgrades = %+v, want %+v", out.Upgrades, in.Upgrades)
	}
	if !reflect.DeepEqual(out.Config, in.Config) {
		t.Errorf("Config = %+v, want %+v", out.Config, in.Config)
	}
	raw, _ := os.ReadFile(filepath.Join(Dir("dev"), "cluster.yaml"))
	if !strings.Contains(string(raw), "duration: 2m6s") {
		t.Errorf("duration not human-readable:\n%s", raw)
	}

	// A state without either field (J1, or an install before jazo upgrade) still loads.
	if err := WriteSecretFile(filepath.Join(Dir("old"), "cluster.yaml"), []byte("name: old\nprofile: local\n")); err != nil {
		t.Fatal(err)
	}
	old, err := Load("old")
	if err != nil || old.Upgrades != nil || old.Config != nil {
		t.Fatalf("Load(old) = %+v, %v", old, err)
	}
	if err := Save(old); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(Dir("old"), "cluster.yaml"))
	if strings.Contains(string(raw), "\nupgrades:") || strings.Contains(string(raw), "\nconfig:") {
		t.Errorf("empty fields written:\n%s", raw)
	}
}
