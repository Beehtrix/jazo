// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeCfg(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "jazo.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoad_appliesLocalDefaults(t *testing.T) {
	c, err := Load(writeCfg(t, "profile: local\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "jazo" || c.Domain != "127.0.0.1.sslip.io" || !c.AllowInternet {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	if c.Ports.HTTP != 8080 || c.Ports.HTTPS != 8443 {
		t.Fatalf("unexpected ports: %+v", c.Ports)
	}
	if c.Registry.Name != "jazo-registry" || c.Registry.Port != 5111 {
		t.Fatalf("unexpected registry: %+v", c.Registry)
	}
}

func TestLoad_overridesDefaults(t *testing.T) {
	c, err := Load(writeCfg(t, "profile: local\nname: x\nports:\n  http: 9000\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "x" || c.Ports.HTTP != 9000 || c.Ports.HTTPS != 8443 {
		t.Fatalf("unexpected config: %+v", c)
	}
}

func TestLoad_rejectsUnknownProfile(t *testing.T) {
	_, err := Load(writeCfg(t, "profile: gpu\n"))
	if err == nil || !strings.Contains(err.Error(), "profil inconnu") {
		t.Fatalf("got %v", err)
	}
}

func TestLoad_rejectsMissingProfile(t *testing.T) {
	if _, err := Load(writeCfg(t, "name: x\n")); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoad_rejectsUnknownKey(t *testing.T) {
	if _, err := Load(writeCfg(t, "profile: local\nbogus: 1\n")); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoad_rejectsOnprem(t *testing.T) {
	_, err := Load(writeCfg(t, "profile: onprem\n"))
	if err == nil || !strings.Contains(err.Error(), "non pris en charge") {
		t.Fatalf("got %v", err)
	}
}

const cloudYAML = `profile: cloud
name: jazo-lab
domain: lab.jazo-groupe.fr
kubeconfig: /lab/out/kubeconfig
registry:
  host: rg.fr-par.scw.cloud
  namespace: jazo-lab
loadBalancerIP: 51.159.1.2
tls:
  acmeEmail: admin@jazo-groupe.fr
`

func TestLoad_cloudDefaults(t *testing.T) {
	c, err := Load(writeCfg(t, cloudYAML))
	if err != nil {
		t.Fatal(err)
	}
	if c.Ports.HTTP != 80 || c.Ports.HTTPS != 443 {
		t.Errorf("cloud ports = %+v, want 80/443 (the redirect must not target :8443)", c.Ports)
	}
	if c.Registry.Auth.User != "nologin" || c.Registry.Auth.PasswordEnv != "SCW_SECRET_KEY" {
		t.Errorf("registry auth defaults = %+v", c.Registry.Auth)
	}
	if c.TLS.Mode != "http01" || c.TLS.Issuer != "staging" || c.ClusterIssuer() != "letsencrypt-staging" {
		t.Errorf("tls defaults = %+v", c.TLS)
	}
	if c.Registry.Name != "" || c.Registry.Port != 0 {
		t.Errorf("cloud has no k3d registry: %+v", c.Registry)
	}
	if c.Registry.PullAuth.User != "nologin" || c.Registry.PullAuth.CredentialsFile != "" {
		t.Errorf("registry pullAuth defaults = %+v", c.Registry.PullAuth)
	}
	if c.LoadBalancerZone != "fr-par-2" || len(c.LoadBalancerSourceRanges) != 1 || c.LoadBalancerSourceRanges[0] != "0.0.0.0/0" {
		t.Errorf("load balancer defaults = %q %v", c.LoadBalancerZone, c.LoadBalancerSourceRanges)
	}
	if got := c.RegistryPath(); got != "rg.fr-par.scw.cloud/jazo-lab" {
		t.Errorf("RegistryPath = %q", got)
	}
	if got := c.BaseURL("api"); got != "https://api.lab.jazo-groupe.fr" {
		t.Errorf("BaseURL = %q, want no port on 443", got)
	}
}

func TestLoad_cloudFull(t *testing.T) {
	home, _ := os.UserHomeDir()
	c, err := Load(writeCfg(t, cloudYAML+`  mode: dns01
  issuer: prod
dns:
  credentialsFile: ~/.jazo/lab/dns-credentials
loadBalancerZone: nl-ams-1
loadBalancerSourceRanges: [203.0.113.0/24, 198.51.100.7/32]
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.ClusterIssuer() != "letsencrypt-prod" || c.TLS.Mode != "dns01" {
		t.Errorf("tls = %+v", c.TLS)
	}
	if want := filepath.Join(home, ".jazo/lab/dns-credentials"); c.DNS.CredentialsFile != want {
		t.Errorf("credentialsFile = %q, want %q (~ expanded)", c.DNS.CredentialsFile, want)
	}
	if c.LoadBalancerZone != "nl-ams-1" || strings.Join(c.LoadBalancerSourceRanges, ",") != "203.0.113.0/24,198.51.100.7/32" {
		t.Errorf("load balancer = %q %v", c.LoadBalancerZone, c.LoadBalancerSourceRanges)
	}
}

func TestLoad_cloudPullAuth(t *testing.T) {
	home, _ := os.UserHomeDir()
	c, err := Load(writeCfg(t, strings.Replace(cloudYAML, "  namespace: jazo-lab\n",
		"  namespace: jazo-lab\n  pullAuth:\n    credentialsFile: ~/.jazo/lab/pull-credentials\n", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".jazo/lab/pull-credentials"); c.Registry.PullAuth.CredentialsFile != want {
		t.Errorf("pullAuth.credentialsFile = %q, want %q (~ expanded)", c.Registry.PullAuth.CredentialsFile, want)
	}
	if c.Registry.PullAuth.User != "nologin" {
		t.Errorf("pullAuth.user = %q, want the nologin default", c.Registry.PullAuth.User)
	}
}

// TestRegistryPullCredentials: with pullAuth the in-cluster credentials come
// from its file only (the push password is not even read); without it they
// are the push credentials.
func TestRegistryPullCredentials(t *testing.T) {
	c := Default(ProfileCloud)
	c.Registry.Host = "rg.fr-par.scw.cloud"
	t.Setenv("SCW_SECRET_KEY", "push-s3cret")
	u, p, err := c.RegistryPullCredentials()
	if err != nil || u != "nologin" || p != "push-s3cret" {
		t.Fatalf("without pullAuth: %q/%q, %v", u, p, err)
	}

	f := filepath.Join(t.TempDir(), "pull-credentials")
	if err := os.WriteFile(f, []byte("SCW_ACCESS_KEY=SCWPULL\nSCW_SECRET_KEY=pull-s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Registry.PullAuth = RegistryPullAuth{User: "puller", CredentialsFile: f}
	t.Setenv("SCW_SECRET_KEY", "")
	u, p, err = c.RegistryPullCredentials()
	if err != nil || u != "puller" || p != "pull-s3cret" {
		t.Fatalf("with pullAuth: %q/%q, %v", u, p, err)
	}

	if err := os.WriteFile(f, []byte("SCW_ACCESS_KEY=SCWPULL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = c.RegistryPullCredentials()
	if err == nil || !strings.Contains(err.Error(), "SCW_SECRET_KEY") || strings.Contains(err.Error(), "SCWPULL") {
		t.Fatalf("err = %v (must name the missing key, never a value)", err)
	}
}

func TestValidate_cloudRequiredFields(t *testing.T) {
	base := func() *Config {
		c := Default(ProfileCloud)
		c.Kubeconfig, c.Domain, c.LoadBalancerIP = "/k", "lab.example.fr", "51.159.1.2"
		c.Registry.Host, c.Registry.Namespace = "rg.fr-par.scw.cloud", "jazo-lab"
		c.TLS.ACMEEmail = "a@b.fr"
		return c
	}
	if err := base().Validate(); err != nil {
		t.Fatalf("valid cloud config rejected: %v", err)
	}
	cases := map[string]func(*Config){
		"kubeconfig":                func(c *Config) { c.Kubeconfig = "" },
		"domain":                    func(c *Config) { c.Domain = "" },
		"registry.host":             func(c *Config) { c.Registry.Host = "" },
		"registry.namespace":        func(c *Config) { c.Registry.Namespace = "" },
		"registry.auth.passwordEnv": func(c *Config) { c.Registry.Auth.PasswordEnv = "" },
		"loadBalancerIP":            func(c *Config) { c.LoadBalancerIP = "" },
		"tls.acmeEmail":             func(c *Config) { c.TLS.ACMEEmail = "" },
		"adresse IP invalide":       func(c *Config) { c.LoadBalancerIP = "not-an-ip" },
		"tls.mode":                  func(c *Config) { c.TLS.Mode = "tls-alpn01" },
		"tls.issuer":                func(c *Config) { c.TLS.Issuer = "letsencrypt-prod" },
		"dns.credentialsFile":       func(c *Config) { c.TLS.Mode = "dns01" },
		"adresse e-mail":            func(c *Config) { c.TLS.ACMEEmail = "admin" },
		"HTTP clair refusé":         func(c *Config) { c.Registry.Host = "10.0.0.5:5000" },
		"registry.pullAuth.user": func(c *Config) {
			c.Registry.PullAuth = RegistryPullAuth{CredentialsFile: "/pull"}
		},
		"loadBalancerZone":            func(c *Config) { c.LoadBalancerZone = "" },
		"loadBalancerZone \"fr par\"": func(c *Config) { c.LoadBalancerZone = "fr par" },
		"loadBalancerSourceRanges":    func(c *Config) { c.LoadBalancerSourceRanges = []string{"203.0.113.7"} },
	}
	for want, mutate := range cases {
		c := base()
		mutate(c)
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
}

func TestValidate_cloudRegistryHostsAllowed(t *testing.T) {
	for _, h := range []string{"rg.fr-par.scw.cloud", "registry.local", "127.0.0.1:5000"} {
		c := Default(ProfileCloud)
		c.Kubeconfig, c.Domain, c.LoadBalancerIP = "/k", "lab.example.fr", "51.159.1.2"
		c.Registry.Host, c.Registry.Namespace, c.TLS.ACMEEmail = h, "jazo-lab", "a@b.fr"
		if err := c.Validate(); err != nil {
			t.Errorf("%s rejected: %v", h, err)
		}
	}
}

func TestValidate_localRejectsPullAuth(t *testing.T) {
	c := Default(ProfileLocal)
	c.Registry.PullAuth.CredentialsFile = "/pull"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "registry.pullAuth") {
		t.Fatalf("err = %v", err)
	}
}

func TestVarsPortsUnchangedForLocal(t *testing.T) {
	c := Default(ProfileLocal)
	if c.TLS != (TLS{}) || c.Kubeconfig != "" || c.Registry.Host != "" {
		t.Errorf("local defaults carry cloud fields: %+v", c)
	}
}

func TestRegistryPassword(t *testing.T) {
	c := Default(ProfileCloud)
	c.Registry.Host = "rg.fr-par.scw.cloud"
	t.Setenv("SCW_SECRET_KEY", "")
	if _, err := c.RegistryPassword(); err == nil || !strings.Contains(err.Error(), "SCW_SECRET_KEY") {
		t.Fatalf("err = %v", err)
	}
	t.Setenv("SCW_SECRET_KEY", "s3cret")
	if p, err := c.RegistryPassword(); err != nil || p != "s3cret" {
		t.Fatalf("RegistryPassword = %q, %v", p, err)
	}
}

func TestReadDNSCredentials(t *testing.T) {
	p := filepath.Join(t.TempDir(), "creds")
	content := "# lab\nexport SCW_ACCESS_KEY=SCWAAA\nSCW_SECRET_KEY=\"sec-ret\"\nSCW_DEFAULT_PROJECT_ID=p\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := ReadDNSCredentials(p)
	if err != nil || c.AccessKey != "SCWAAA" || c.SecretKey != "sec-ret" {
		t.Fatalf("got %+v, %v", c, err)
	}
	if err := os.WriteFile(p, []byte("SCW_ACCESS_KEY=SCWAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = ReadDNSCredentials(p)
	if err == nil || !strings.Contains(err.Error(), "SCW_SECRET_KEY") || strings.Contains(err.Error(), "SCWAAA") {
		t.Fatalf("err = %v (must name the missing key, never a value)", err)
	}
}

func TestValidate_rejectsBadDomain(t *testing.T) {
	for _, d := range []string{"Api_Host", "Nom"} {
		c := Default(ProfileLocal)
		c.Domain = d
		if err := c.Validate(); err == nil {
			t.Fatalf("domain %q should be rejected", d)
		}
	}
}

func TestBaseURL(t *testing.T) {
	got := Default(ProfileLocal).BaseURL("api")
	if want := "https://api.127.0.0.1.sslip.io:8443"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestLoad_auditRetentionDefault(t *testing.T) {
	for _, p := range []string{"local", "cloud"} {
		if got := Default(Profile(p)).Audit.RetentionDays; got != DefaultAuditRetentionDays {
			t.Errorf("%s: default audit.retentionDays = %d, want %d", p, got, DefaultAuditRetentionDays)
		}
	}
	if DefaultAuditRetentionDays != 365 {
		t.Errorf("DefaultAuditRetentionDays = %d, want 365", DefaultAuditRetentionDays)
	}
	c, err := Load(writeCfg(t, "profile: local\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Audit.RetentionDays != 365 {
		t.Errorf("audit.retentionDays without an audit section = %d, want 365", c.Audit.RetentionDays)
	}
	c, err = Load(writeCfg(t, "profile: local\naudit:\n  retentionDays: 30\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Audit.RetentionDays != 30 {
		t.Errorf("audit.retentionDays = %d, want 30", c.Audit.RetentionDays)
	}
}

func TestValidate_auditRetentionBounds(t *testing.T) {
	for _, d := range []int{1, 365, 3650} {
		c := Default(ProfileLocal)
		c.Audit.RetentionDays = d
		if err := c.Validate(); err != nil {
			t.Errorf("audit.retentionDays %d: %v", d, err)
		}
	}
	for _, d := range []int{-1, 0, 3651} {
		_, err := Load(writeCfg(t, "profile: local\naudit:\n  retentionDays: "+strconv.Itoa(d)+"\n"))
		if err == nil || !strings.Contains(err.Error(), "audit.retentionDays doit être compris entre 1 et 3650") {
			t.Errorf("audit.retentionDays %d: err = %v", d, err)
		}
	}
}

// A configuration recorded before the audit section existed (state of an
// older install, reused by jazo upgrade) keeps the default retention.
func TestAuditRetention_unsetMeansDefault(t *testing.T) {
	var c Config
	if got := c.AuditRetentionDays(); got != 365 {
		t.Errorf("AuditRetentionDays() of a config without audit = %d, want 365", got)
	}
	c.Audit.RetentionDays = 30
	if got := c.AuditRetentionDays(); got != 30 {
		t.Errorf("AuditRetentionDays() = %d, want 30", got)
	}
}

func TestLoad_spendLogRetentionDefault(t *testing.T) {
	for _, p := range []string{"local", "cloud"} {
		if got := Default(Profile(p)).Audit.SpendLogRetentionDays; got != DefaultSpendLogRetentionDays {
			t.Errorf("%s: default audit.spendLogRetentionDays = %d, want %d", p, got, DefaultSpendLogRetentionDays)
		}
	}
	if DefaultSpendLogRetentionDays != 35 {
		t.Errorf("DefaultSpendLogRetentionDays = %d, want 35", DefaultSpendLogRetentionDays)
	}
	c, err := Load(writeCfg(t, "profile: local\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Audit.SpendLogRetentionDays != 35 {
		t.Errorf("audit.spendLogRetentionDays without the key = %d, want 35", c.Audit.SpendLogRetentionDays)
	}
	c, err = Load(writeCfg(t, "profile: local\naudit:\n  retentionDays: 30\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Audit.SpendLogRetentionDays != 35 {
		t.Errorf("audit.spendLogRetentionDays with an audit section without the key = %d, want 35", c.Audit.SpendLogRetentionDays)
	}
	c, err = Load(writeCfg(t, "profile: local\naudit:\n  spendLogRetentionDays: 7\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Audit.SpendLogRetentionDays != 7 || c.Audit.RetentionDays != 365 {
		t.Errorf("audit = %+v, want spendLogRetentionDays 7 and retentionDays 365", c.Audit)
	}
}

func TestValidate_spendLogRetentionBounds(t *testing.T) {
	for _, d := range []int{1, 35, 3650} {
		c := Default(ProfileLocal)
		c.Audit.SpendLogRetentionDays = d
		if err := c.Validate(); err != nil {
			t.Errorf("audit.spendLogRetentionDays %d: %v", d, err)
		}
	}
	for _, d := range []int{-1, 0, 3651} {
		_, err := Load(writeCfg(t, "profile: local\naudit:\n  spendLogRetentionDays: "+strconv.Itoa(d)+"\n"))
		if err == nil || !strings.Contains(err.Error(), "audit.spendLogRetentionDays doit être compris entre 1 et 3650") {
			t.Errorf("audit.spendLogRetentionDays %d: err = %v", d, err)
		}
	}
}

// A configuration recorded before this key existed (state of an older
// install, reused by jazo upgrade) keeps the default retention.
func TestSpendLogRetention_unsetMeansDefault(t *testing.T) {
	var c Config
	if got := c.SpendLogRetentionDays(); got != 35 {
		t.Errorf("SpendLogRetentionDays() of a config without the key = %d, want 35", got)
	}
	c.Audit.SpendLogRetentionDays = 7
	if got := c.SpendLogRetentionDays(); got != 7 {
		t.Errorf("SpendLogRetentionDays() = %d, want 7", got)
	}
}

func TestLoad_cost(t *testing.T) {
	c, err := Load(writeCfg(t, "profile: local\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Cost.Currency != "EUR" || c.Cost.GPUHour != 0 || c.Cost.GPU != (GPUCost{}) || c.Cost.APIReferencePerMillionTokens != 0 {
		t.Errorf("cost without a cost section = %+v, want EUR and zeros", c.Cost)
	}
	c, err = Load(writeCfg(t, `profile: local
cost:
  currency: USD
  gpuHour: 0.79
  gpu:
    purchasePrice: 9000
    amortizationYears: 3
    powerWatts: 300
    kWhPrice: 0.2
    licensePerYear: 100
  apiReferencePerMillionTokens: 0.75
`))
	if err != nil {
		t.Fatal(err)
	}
	want := Cost{Currency: "USD", GPUHour: 0.79, APIReferencePerMillionTokens: 0.75,
		GPU: GPUCost{PurchasePrice: 9000, AmortizationYears: 3, PowerWatts: 300, KWhPrice: 0.2, LicensePerYear: 100}}
	if c.Cost != want {
		t.Errorf("cost = %+v, want %+v", c.Cost, want)
	}
}

func TestValidate_cost(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"gpu:\n    purchasePrice: 9000\n    amortizationYears: 0", "cost.gpu.amortizationYears doit être positif"},
		{"gpu:\n    purchasePrice: 9000", "cost.gpu.amortizationYears doit être positif"},
		{"gpuHour: -1", "cost.gpuHour"},
		{"apiReferencePerMillionTokens: -0.5", "cost.apiReferencePerMillionTokens"},
		{"gpu:\n    purchasePrice: -1\n    amortizationYears: 3", "cost.gpu.purchasePrice"},
		{"gpu:\n    amortizationYears: -3", "cost.gpu.amortizationYears"},
		{"gpu:\n    powerWatts: -300", "cost.gpu.powerWatts"},
		{"gpu:\n    kWhPrice: -0.2", "cost.gpu.kWhPrice"},
		{"gpu:\n    licensePerYear: -1", "cost.gpu.licensePerYear"},
		// YAML accepts these floats: neither may reach a recording rule.
		{"gpuHour: .nan", "cost.gpuHour"},
		{"gpuHour: .inf", "cost.gpuHour"},
		{"currency: euros", "cost.currency"},
		{"currency: \"\"", "cost.currency"},
	} {
		_, err := Load(writeCfg(t, "profile: local\ncost:\n  "+tc.yaml+"\n"))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("cost %q: err = %v, want %q", tc.yaml, err, tc.want)
		}
	}
	c := Default(ProfileLocal)
	c.Cost.GPU = GPUCost{AmortizationYears: 3}
	if err := c.Validate(); err != nil {
		t.Errorf("amortizationYears without a purchase price: %v", err)
	}
}

// A configuration recorded before the cost section existed (state of an
// older install, reused by jazo upgrade) is priced in euros.
func TestCostCurrency_unsetMeansEUR(t *testing.T) {
	var c Config
	if got := c.CostCurrency(); got != "EUR" {
		t.Errorf("CostCurrency() of a config without cost = %q, want EUR", got)
	}
	c.Cost.Currency = "CHF"
	if got := c.CostCurrency(); got != "CHF" {
		t.Errorf("CostCurrency() = %q, want CHF", got)
	}
}

func TestValidCurrency(t *testing.T) {
	for _, ok := range []string{"EUR", "CHF", "USD"} {
		if err := ValidCurrency(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "eur", "EURO", "EU", "E1R", "EUR ", "€"} {
		if err := ValidCurrency(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
