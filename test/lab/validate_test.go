// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build lab

// Package lab checks the OpenTofu roots of the Scaleway lab (lab/bootstrap,
// lab/main) without any credential: formatting, validation, the cost-safe
// defaults, and the absence of secrets in the files.
package lab

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"jazo.ai/platform/internal/config"
)

var roots = []string{"bootstrap", "main"}

// labDir returns the absolute path of lab/ at the repository root.
func labDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test file")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "..", "lab")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("lab directory missing: %v", err)
	}
	return dir
}

// tofu runs OpenTofu in dir with a private data directory, so that the real
// working directory (initialised backend, encrypted state) is never touched.
func tofu(t *testing.T, dir, dataDir string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("tofu"); err != nil {
		t.Fatal("tofu not found in PATH (OpenTofu 1.12.1 required)")
	}
	cmd := exec.Command("tofu", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TF_IN_AUTOMATION=1", "TF_DATA_DIR="+dataDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("tofu %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
}

func TestRootsFormattedAndValid(t *testing.T) {
	lab := labDir(t)
	for _, r := range roots {
		t.Run(r, func(t *testing.T) {
			dir, data := filepath.Join(lab, r), t.TempDir()
			tofu(t, dir, data, "fmt", "-check", "-recursive", "-diff")
			tofu(t, dir, data, "init", "-backend=false", "-input=false")
			tofu(t, dir, data, "validate")
		})
	}
}

// variableDefault returns the raw default expression of a variable block.
func variableDefault(t *testing.T, file, name string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)variable\s+"` + regexp.QuoteMeta(name) + `"\s*\{(.*?)\n\}`).FindSubmatch(b)
	if block == nil {
		t.Fatalf("variable %q not found in %s", name, file)
	}
	def := regexp.MustCompile(`(?m)^\s*default\s*=\s*(.+?)\s*$`).FindSubmatch(block[1])
	if def == nil {
		t.Fatalf("variable %q has no default in %s", name, file)
	}
	return string(def[1])
}

func TestMainDefaults(t *testing.T) {
	vars := filepath.Join(labDir(t), "main", "variables.tf")
	want := map[string]string{
		"gpu_pool_size":           "0",
		"kubernetes_version":      `"1.37.1"`,
		"cpu_node_type":           `"POP2-2C-8G"`,
		"cpu_pool_size":           "2",
		"cpu_root_volume_size_gb": "50",
		"gpu_node_type":           `"L4-1-24G"`,
		"zone":                    `"fr-par-2"`,
		"region":                  `"fr-par"`,
		"domain":                  `"lab.jazo-groupe.fr"`,
		"parent_domain":           `"jazo-groupe.fr"`,
		"tls_issuer":              `"staging"`,
	}
	for name, v := range want {
		if got := variableDefault(t, vars, name); got != v {
			t.Errorf("default of %s = %s, want %s", name, got, v)
		}
	}
}

func TestClusterSettings(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(labDir(t), "main", "cluster.tf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`type = "kapsule"`, `cni = "cilium"`, `delete_additional_resources = true`, `private_network_id`} {
		if !regexp.MustCompile(regexp.QuoteMeta(s)).Match(normalizeSpaces(b)) {
			t.Errorf("cluster.tf lacks %s", s)
		}
	}
}

func normalizeSpaces(b []byte) []byte {
	return regexp.MustCompile(`[ \t]+=[ \t]+`).ReplaceAll(b, []byte(" = "))
}

// TestNoSecretInLab fails when a file under lab/ (outside the ignored
// .terraform/ and out/ directories), the Makefile or the verify script holds a literal Scaleway key, a UUID
// secret, an access_key/secret_key value or the local state passphrase.
func TestNoSecretInLab(t *testing.T) {
	lab := labDir(t)
	accessKey := regexp.MustCompile(`SCW[A-Z0-9]{17}`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	literalKey := regexp.MustCompile(`(?i)(access_key|secret_key)\s*=\s*"[^"$]`)
	var passphrase string
	if home, err := os.UserHomeDir(); err == nil {
		if b, err := os.ReadFile(filepath.Join(home, ".jazo", "lab", "state-passphrase")); err == nil {
			passphrase = strings.TrimSpace(string(b))
		}
	}
	scan := func(rel string, b []byte) {
		if accessKey.Find(b) != nil {
			t.Errorf("%s: Scaleway access key pattern found", rel)
		}
		if m := uuid.Find(b); m != nil {
			t.Errorf("%s: UUID found (secret key or hard-coded id): %s", rel, m)
		}
		if literalKey.Match(b) {
			t.Errorf("%s: literal access_key/secret_key value", rel)
		}
		if passphrase != "" && strings.Contains(string(b), passphrase) {
			t.Errorf("%s: state passphrase found", rel)
		}
	}
	// Files outside lab/ that handle the lab credentials.
	for _, f := range []string{"Makefile", filepath.Join("scripts", "lab-verify-empty.sh")} {
		b, err := os.ReadFile(filepath.Join(lab, "..", f))
		if err != nil {
			t.Fatal(err)
		}
		scan(f, b)
	}
	err := filepath.WalkDir(lab, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".terraform", ".terraform-validate", "out":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.Contains(d.Name(), ".tfstate") || d.Name() == ".terraform.lock.hcl" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(lab, path)
		scan(rel, b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestBootstrapKeySplit checks the rights of the three IAM applications: the
// keys that enter the cluster (DNS-01, registry pulls) only hold what they
// use; the jazo-lab key (OpenTofu, pushes) stays on this machine.
func TestBootstrapKeySplit(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(labDir(t), "bootstrap", "main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	policy := func(name string) string {
		m := regexp.MustCompile(`(?s)resource "scaleway_iam_policy" "` + name + `" \{(.*?)\n\}`).FindSubmatch(b)
		if m == nil {
			t.Fatalf("policy %s not found", name)
		}
		return string(m[1])
	}
	sets := func(body string) []string {
		var out []string
		for _, m := range regexp.MustCompile(`"([A-Za-z]+(?:FullAccess|ReadOnly))"`).FindAllStringSubmatch(body, -1) {
			out = append(out, m[1])
		}
		return out
	}
	if got := sets(policy("dns")); strings.Join(got, ",") != "DomainsDNSFullAccess" || !strings.Contains(policy("dns"), "local.dns_project_id") {
		t.Errorf("jazo-lab-dns permissions = %v, want DomainsDNSFullAccess on the DNS project only", got)
	}
	if got := sets(policy("pull")); strings.Join(got, ",") != "ContainerRegistryReadOnly" || !strings.Contains(policy("pull"), "scaleway_account_project.lab.id") {
		t.Errorf("jazo-lab-pull permissions = %v, want ContainerRegistryReadOnly on project jazo-lab only", got)
	}
	for _, f := range []string{"dns_credentials", "pull_credentials", "credentials"} {
		m := regexp.MustCompile(`(?s)resource "local_sensitive_file" "` + f + `" \{(.*?)\n\}`).FindSubmatch(b)
		if m == nil || !strings.Contains(string(m[1]), `file_permission      = "0600"`) {
			t.Errorf("local_sensitive_file.%s missing or not 0600", f)
		}
	}
}

// TestTemplateRendersValidConfig renders jazo.cloud.yaml.tftpl with
// `tofu console` (no provider, no credential) and loads it as jazo.yaml: the
// pull and DNS keys are the dedicated files, the zone and the source ranges
// come from lab/main.
func TestTemplateRendersValidConfig(t *testing.T) {
	if _, err := exec.LookPath("tofu"); err != nil {
		t.Fatal("tofu not found in PATH (OpenTofu 1.12.1 required)")
	}
	tpl := filepath.Join(labDir(t), "main", "jazo.cloud.yaml.tftpl")
	expr := `templatefile("` + tpl + `", {domain = "lab.jazo-groupe.fr", kubeconfig = "/lab/out/kubeconfig",
		registry = "rg.fr-par.scw.cloud/jazo-lab", lb_ip = "51.159.1.2", zone = "fr-par-2",
		lb_source_ranges = ["203.0.113.7/32"], tls_issuer = "staging", tls_mode = "dns01", acme_email = "admin@jazo-groupe.fr"})`
	cmd := exec.Command("tofu", "console")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader(strings.ReplaceAll(expr, "\n", " ") + "\n")
	cmd.Env = append(os.Environ(), "TF_DATA_DIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("tofu console: %v\n%s", err, out)
	}
	// The console prints a heredoc: <<EOT ... EOT.
	rendered := regexp.MustCompile(`(?s)<<EOT\n(.*)\nEOT`).FindSubmatch(out)
	if rendered == nil {
		t.Fatalf("unexpected console output:\n%s", out)
	}
	p := filepath.Join(t.TempDir(), "jazo.yaml")
	if err := os.WriteFile(p, rendered[1], 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatalf("rendered jazo.yaml rejected: %v\n%s", err, rendered[1])
	}
	home, _ := os.UserHomeDir()
	if want := filepath.Join(home, ".jazo/lab/pull-credentials"); cfg.Registry.PullAuth.CredentialsFile != want || cfg.Registry.PullAuth.User != "nologin" {
		t.Errorf("pullAuth = %+v, want nologin + %s", cfg.Registry.PullAuth, want)
	}
	if want := filepath.Join(home, ".jazo/lab/dns-credentials"); cfg.DNS.CredentialsFile != want {
		t.Errorf("dns.credentialsFile = %q, want %q", cfg.DNS.CredentialsFile, want)
	}
	// Demonstration values of the cost model (ADR 0010).
	if want := (config.Cost{Currency: "EUR", GPUHour: 0.79, APIReferencePerMillionTokens: 0.75}); cfg.Cost != want {
		t.Errorf("cost = %+v, want %+v", cfg.Cost, want)
	}
	if cfg.LoadBalancerZone != "fr-par-2" || strings.Join(cfg.LoadBalancerSourceRanges, ",") != "203.0.113.7/32" {
		t.Errorf("load balancer = %q %v", cfg.LoadBalancerZone, cfg.LoadBalancerSourceRanges)
	}
	if cfg.Registry.Auth.PasswordEnv != "SCW_SECRET_KEY" {
		t.Errorf("push password env = %q", cfg.Registry.Auth.PasswordEnv)
	}
}
