// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(args ...string) (stdout, stderr string, err error) {
	var out, errOut bytes.Buffer
	cmd := NewRootCmd("dev")
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestPreflightCommand_rejectsUnsupportedProfile(t *testing.T) {
	_, stderr, err := run("preflight", "--profile", "onprem")
	if err == nil || !strings.Contains(err.Error(), "non pris en charge") {
		t.Fatalf("err = %v, want the unsupported profile error", err)
	}
	if !strings.Contains(stderr, "non pris en charge") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPreflightCommand_cloudRequiresItsFields(t *testing.T) {
	_, stderr, err := run("preflight", "--profile", "cloud")
	if err == nil || !strings.Contains(stderr, "« kubeconfig » est obligatoire") {
		t.Fatalf("err = %v, stderr = %q", err, stderr)
	}
}

func TestLoadConfigWithKubeconfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "jazo.yaml")
	cloud := "profile: cloud\ndomain: lab.example.fr\nregistry: {host: rg.fr-par.scw.cloud, namespace: jazo-lab}\n" +
		"loadBalancerIP: 51.159.1.2\ntls: {acmeEmail: a@b.fr}\n"
	if err := os.WriteFile(p, []byte(cloud), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfigWithKubeconfig(p, "", ""); err == nil || !strings.Contains(err.Error(), "kubeconfig") {
		t.Fatalf("missing kubeconfig accepted: %v", err)
	}
	cfg, err := loadConfigWithKubeconfig(p, "", "/lab/out/kubeconfig")
	if err != nil || cfg.Kubeconfig != "/lab/out/kubeconfig" {
		t.Fatalf("--kubeconfig not applied: %+v, %v", cfg, err)
	}
	if _, err := loadConfigWithKubeconfig("", "local", "/k"); err == nil {
		t.Fatal("--kubeconfig accepted in local")
	}
}
