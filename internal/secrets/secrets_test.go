// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package secrets

import (
	"context"
	"regexp"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/kube"
)

func TestRandomToken_format(t *testing.T) {
	tok, err := RandomToken("sk-jazo-", 16)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^sk-jazo-[0-9a-f]{32}$`).MatchString(tok) {
		t.Fatalf("bad token %q", tok)
	}
	other, _ := RandomToken("sk-jazo-", 16)
	if tok == other {
		t.Fatal("tokens must differ")
	}
}

func secret(ns, name string, data map[string]string) *corev1.Secret {
	d := map[string][]byte{}
	for k, v := range data {
		d[k] = []byte(v)
	}
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Data: d}
}

func TestEnsure_createsAllFive(t *testing.T) {
	cs := kubefake.NewSimpleClientset()
	c := &kube.Client{Typed: cs}
	gen, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Ensure(context.Background(), c, gen)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *gen {
		t.Fatalf("got %+v want %+v", got, gen)
	}
	ctx := context.Background()
	check := func(ns, name, key, want string) {
		t.Helper()
		v, err := c.ReadSecretKey(ctx, ns, name, key)
		if err != nil {
			t.Fatalf("%s/%s: %v", ns, name, err)
		}
		if string(v) != want {
			t.Fatalf("%s/%s[%s]=%q want %q", ns, name, key, v, want)
		}
	}
	check("jazo-gateway", "litellm-secrets", "LITELLM_MASTER_KEY", gen.LiteLLMMasterKey)
	check("jazo-gateway", "litellm-secrets", "LITELLM_SALT_KEY", gen.LiteLLMSaltKey)
	check("jazo-auth", "keycloak-admin", "username", "admin")
	check("jazo-auth", "keycloak-admin", "password", gen.KeycloakAdminPassword)
	check("jazo-auth", "grafana-oidc-client", "client-secret", gen.GrafanaOIDCClientSecret)
	check("jazo-monitoring", "grafana-oidc-client", "client-secret", gen.GrafanaOIDCClientSecret)
	check("jazo-monitoring", "grafana-admin", "admin-user", "admin")
	check("jazo-monitoring", "grafana-admin", "admin-password", gen.GrafanaAdminPassword)
	check("jazo-chat", "openwebui-secret", "WEBUI_SECRET_KEY", gen.OpenWebUISecretKey)
	check("jazo-auth", "openwebui-oidc-client", "client-secret", gen.OpenWebUIOIDCClientSecret)
	check("jazo-chat", "openwebui-oidc-client", "client-secret", gen.OpenWebUIOIDCClientSecret)
	check("jazo-chat", "openwebui-admin", "WEBUI_ADMIN_EMAIL", OpenWebUIAdminEmail)
	check("jazo-chat", "openwebui-admin", "WEBUI_ADMIN_PASSWORD", gen.OpenWebUIAdminPassword)
	if gen.OpenWebUIAdminPassword == "" {
		t.Fatal("no Open WebUI admin password generated")
	}
	check("jazo-monitoring", AuditIngestSecret, "token", gen.AuditIngestToken)
	check("jazo-gateway", LiteLLMAuditSecret, "GENERIC_LOGGER_HEADERS", "X-Jazo-Audit-Token="+gen.AuditIngestToken)
	if !strings.HasPrefix(gen.AuditIngestToken, "jzaud-") || len(gen.AuditIngestToken) != len("jzaud-")+64 {
		t.Fatalf("audit token %d bytes, want jzaud- and 32 random bytes", len(gen.AuditIngestToken))
	}
	check("jazo-product", PlatformMCPSecret, "token", gen.PlatformMCPToken)
	if !strings.HasPrefix(gen.PlatformMCPToken, "jzmcp-") || len(gen.PlatformMCPToken) != len("jzmcp-")+64 {
		t.Fatalf("MCP token %d bytes, want jzmcp- and 32 random bytes", len(gen.PlatformMCPToken))
	}
	// Copies mounted by the operator in jazo-product.
	check("jazo-product", "litellm-secrets", "LITELLM_MASTER_KEY", gen.LiteLLMMasterKey)
	if v, err := c.ReadSecretKey(ctx, "jazo-product", "litellm-secrets", "LITELLM_SALT_KEY"); err == nil {
		t.Errorf("jazo-product/litellm-secrets carries LITELLM_SALT_KEY (%d bytes): the operator only needs the master key", len(v))
	}
	check("jazo-product", "keycloak-admin", "username", "admin")
	check("jazo-product", "keycloak-admin", "password", gen.KeycloakAdminPassword)
	for _, ns := range []string{"jazo-auth", "jazo-gateway", "jazo-monitoring", "jazo-models", "jazo-product", "jazo-chat"} {
		if _, err := cs.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{}); err != nil {
			t.Fatalf("namespace %s: %v", ns, err)
		}
	}
}

func TestEnsure_keeps_existing_secret(t *testing.T) {
	cs := kubefake.NewSimpleClientset(secret("jazo-gateway", "litellm-secrets", map[string]string{
		"LITELLM_MASTER_KEY": "sk-jazo-existing", "LITELLM_SALT_KEY": "salt-existing",
	}))
	c := &kube.Client{Typed: cs}
	gen, _ := Generate()
	got, err := Ensure(context.Background(), c, gen)
	if err != nil {
		t.Fatal(err)
	}
	if got.LiteLLMMasterKey != "sk-jazo-existing" || got.LiteLLMSaltKey != "salt-existing" {
		t.Fatalf("existing values not kept: %+v", got)
	}
	if got.KeycloakAdminPassword != gen.KeycloakAdminPassword {
		t.Fatal("new secrets should use generated values")
	}
}

// The jazo-product copies take the values already in place in the source
// namespaces, not freshly generated ones.
func TestEnsure_copiesExistingValues(t *testing.T) {
	cs := kubefake.NewSimpleClientset(
		secret("jazo-gateway", "litellm-secrets", map[string]string{
			"LITELLM_MASTER_KEY": "sk-jazo-existing", "LITELLM_SALT_KEY": "salt-existing",
		}),
		secret("jazo-auth", "keycloak-admin", map[string]string{"username": "admin", "password": "kc-existing"}),
	)
	c := &kube.Client{Typed: cs}
	gen, _ := Generate()
	if _, err := Ensure(context.Background(), c, gen); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, kv := range [][3]string{
		{"litellm-secrets", "LITELLM_MASTER_KEY", "sk-jazo-existing"},
		{"keycloak-admin", "password", "kc-existing"},
	} {
		v, err := c.ReadSecretKey(ctx, "jazo-product", kv[0], kv[1])
		if err != nil || string(v) != kv[2] {
			t.Errorf("jazo-product/%s[%s] = %q (%v), want %q", kv[0], kv[1], v, err, kv[2])
		}
	}
}

func TestEnsure_conflictingProductCopy(t *testing.T) {
	cs := kubefake.NewSimpleClientset(
		secret("jazo-auth", "keycloak-admin", map[string]string{"username": "admin", "password": "a"}),
		secret("jazo-product", "keycloak-admin", map[string]string{"username": "admin", "password": "b"}),
	)
	gen, _ := Generate()
	_, err := Ensure(context.Background(), &kube.Client{Typed: cs}, gen)
	if err == nil || !strings.Contains(err.Error(), "jazo-auth/keycloak-admin") || !strings.Contains(err.Error(), "jazo-product/keycloak-admin") {
		t.Fatalf("expected conflict error naming both, got %v", err)
	}
}

// A copy written before it was reduced to the master key (it also carries the
// salt key) is accepted; a copy with another master key is refused.
func TestEnsure_litellmCopyComparesTheMasterKeyOnly(t *testing.T) {
	src := secret("jazo-gateway", "litellm-secrets", map[string]string{
		"LITELLM_MASTER_KEY": "sk-jazo-existing", "LITELLM_SALT_KEY": "salt-existing",
	})
	gen, _ := Generate()
	old := secret("jazo-product", "litellm-secrets", map[string]string{
		"LITELLM_MASTER_KEY": "sk-jazo-existing", "LITELLM_SALT_KEY": "salt-existing",
	})
	if _, err := Ensure(context.Background(), &kube.Client{Typed: kubefake.NewSimpleClientset(src.DeepCopy(), old)}, gen); err != nil {
		t.Fatalf("copy with the salt key: %v", err)
	}
	drifted := secret("jazo-product", "litellm-secrets", map[string]string{"LITELLM_MASTER_KEY": "sk-jazo-other"})
	_, err := Ensure(context.Background(), &kube.Client{Typed: kubefake.NewSimpleClientset(src.DeepCopy(), drifted)}, gen)
	if err == nil || !strings.Contains(err.Error(), "jazo-product/litellm-secrets") {
		t.Fatalf("drifted master key: err = %v, want a conflict", err)
	}
}

func TestEnsure_conflictingGrafanaSecrets(t *testing.T) {
	cs := kubefake.NewSimpleClientset(
		secret("jazo-auth", "grafana-oidc-client", map[string]string{"client-secret": "a"}),
		secret("jazo-monitoring", "grafana-oidc-client", map[string]string{"client-secret": "b"}),
	)
	gen, _ := Generate()
	_, err := Ensure(context.Background(), &kube.Client{Typed: cs}, gen)
	if err == nil || !strings.Contains(err.Error(), "jazo-auth") || !strings.Contains(err.Error(), "jazo-monitoring") {
		t.Fatalf("expected conflict error naming both, got %v", err)
	}
}

func TestEnsure_conflictingOpenWebUIOIDCSecrets(t *testing.T) {
	const auth, chat = "3f1c9a7e5b2d4f6081a3c5e7f9b1d3e5a7c9e1f3b5d7f9a1", "8e2b4d6f0a1c3e5f7b9d1f3a5c7e9b1d3f5a7c9e1b3d5f7a"
	cs := kubefake.NewSimpleClientset(
		secret("jazo-auth", "openwebui-oidc-client", map[string]string{"client-secret": auth}),
		secret("jazo-chat", "openwebui-oidc-client", map[string]string{"client-secret": chat}),
	)
	gen, _ := Generate()
	_, err := Ensure(context.Background(), &kube.Client{Typed: cs}, gen)
	if err == nil || !strings.Contains(err.Error(), "jazo-auth/openwebui-oidc-client") || !strings.Contains(err.Error(), "jazo-chat/openwebui-oidc-client") {
		t.Fatalf("expected conflict error naming both, got %v", err)
	}
	for _, v := range []string{auth, chat, gen.OpenWebUIOIDCClientSecret} {
		if strings.Contains(err.Error(), v) {
			t.Fatalf("error prints a secret value: %v", err)
		}
	}
	// The advice (delete the jazo-chat copy) does resynchronise.
	if !strings.Contains(err.Error(), "supprimez jazo-chat/openwebui-oidc-client") {
		t.Fatalf("error does not tell to delete the jazo-chat copy: %v", err)
	}
	if err := cs.CoreV1().Secrets("jazo-chat").Delete(context.Background(), "openwebui-oidc-client", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	got, err := Ensure(context.Background(), &kube.Client{Typed: cs}, gen)
	if err != nil || got.OpenWebUIOIDCClientSecret != auth {
		t.Fatalf("after deleting the copy: %v, secret kept = %t", err, got != nil && got.OpenWebUIOIDCClientSecret == auth)
	}
}

// A missing jazo-monitoring copy of grafana-oidc-client takes the value in
// place in jazo-auth (the one Keycloak knows), not a fresh one.
func TestEnsure_grafanaCopyTakesAuthValue(t *testing.T) {
	const auth = "c4e6a8b0d2f41a3c5e7f9b1d3e5a7c9e1f3b5d7f9a1c3e5b"
	cs := kubefake.NewSimpleClientset(secret("jazo-auth", "grafana-oidc-client", map[string]string{"client-secret": auth}))
	gen, _ := Generate()
	got, err := Ensure(context.Background(), &kube.Client{Typed: cs}, gen)
	if err != nil {
		t.Fatal(err)
	}
	if got.GrafanaOIDCClientSecret != auth {
		t.Errorf("GrafanaOIDCClientSecret is not the jazo-auth value")
	}
	v, err := (&kube.Client{Typed: cs}).ReadSecretKey(context.Background(), "jazo-monitoring", "grafana-oidc-client", "client-secret")
	if err != nil || string(v) != auth {
		t.Errorf("jazo-monitoring/grafana-oidc-client is not the jazo-auth value (%v)", err)
	}
}

// An existing Open WebUI key (sessions and OAuth tokens encrypted with it)
// and client secret are kept on reinstall: a new key would log everyone out
// and make the stored OAuth tokens unreadable.
func TestEnsure_keepsOpenWebUISecrets(t *testing.T) {
	cs := kubefake.NewSimpleClientset(
		secret("jazo-chat", "openwebui-secret", map[string]string{"WEBUI_SECRET_KEY": "webui-existing"}),
		secret("jazo-auth", "openwebui-oidc-client", map[string]string{"client-secret": "oidc-existing"}),
		secret("jazo-chat", "openwebui-admin", map[string]string{"WEBUI_ADMIN_EMAIL": OpenWebUIAdminEmail, "WEBUI_ADMIN_PASSWORD": "admin-existing"}),
		secret("jazo-product", PlatformMCPSecret, map[string]string{"token": "mcp-existing"}),
	)
	gen, _ := Generate()
	got, err := Ensure(context.Background(), &kube.Client{Typed: cs}, gen)
	if err != nil {
		t.Fatal(err)
	}
	if got.OpenWebUISecretKey != "webui-existing" || got.OpenWebUIOIDCClientSecret != "oidc-existing" || got.OpenWebUIAdminPassword != "admin-existing" {
		t.Fatalf("existing values not kept: %q %q %q", got.OpenWebUISecretKey, got.OpenWebUIOIDCClientSecret, got.OpenWebUIAdminPassword)
	}
	if got.PlatformMCPToken != "mcp-existing" {
		t.Fatal("the existing MCP token is not kept")
	}
	// The missing jazo-chat copy takes the value in place in jazo-auth.
	v, err := (&kube.Client{Typed: cs}).ReadSecretKey(context.Background(), "jazo-chat", "openwebui-oidc-client", "client-secret")
	if err != nil || string(v) != "oidc-existing" {
		t.Fatalf("jazo-chat/openwebui-oidc-client = %q (%v), want the jazo-auth value", v, err)
	}
}

func TestVars_local(t *testing.T) {
	cfg := config.Default(config.ProfileLocal)
	cfg.Name = "dev"
	got := Vars(cfg, "k3d-jazo-registry:5000/jazo/operator:v0.1.0", "k3d-jazo-registry:5000/jazo/api:v0.1.0")
	want := map[string]string{
		"JAZO_OPERATOR_IMAGE": "k3d-jazo-registry:5000/jazo/operator:v0.1.0",
		"JAZO_API_IMAGE":      "k3d-jazo-registry:5000/jazo/api:v0.1.0",
		"JAZO_CLUSTER_NAME":   "dev",
		"JAZO_PROFILE":        "local",
		"JAZO_DOMAIN":         cfg.Domain,
		"JAZO_HTTPS_PORT":     "8443",
		// The origin a browser serialises (window.location.origin): the port
		// is kept when it is not 443.
		"JAZO_CONSOLE_ORIGIN": "https://console." + cfg.Domain + ":8443",
		"JAZO_ALLOW_INTERNET": "true",
		// Read by the cloud profile only (clusters/cloud, infrastructure/configs/cloud-*).
		"JAZO_TLS_ISSUER": "letsencrypt-staging",
		"JAZO_TLS_MODE":   "http01",
		"JAZO_LB_IP":      "",
		"JAZO_ACME_EMAIL": "",
		"JAZO_LB_ZONE":    "fr-par-2",
		// A JSON list: Flux substitutes it as a YAML flow sequence.
		"JAZO_LB_SOURCE_RANGES": `["0.0.0.0/0"]`,
		// Loki retention_period: 365 days by default.
		"AUDIT_RETENTION": "8760h",
		// Retention of LiteLLM's spend logs, in days (CronJob spend-log-purge).
		"SPEND_LOG_RETENTION": "35",
		// Cost model (rules-cost.yaml): no cost section.
		"COST_GPU_HOUR":               "0",
		"COST_API_REFERENCE_PER_MTOK": "0",
		"COST_CURRENCY":               "EUR",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Fatalf("%s=%q want %q", k, got[k], v)
		}
	}
}

func TestVars_cloud(t *testing.T) {
	cfg := config.Default(config.ProfileCloud)
	cfg.Name, cfg.Domain, cfg.LoadBalancerIP = "jazo-lab", "lab.jazo-groupe.fr", "51.159.1.2"
	cfg.TLS = config.TLS{Mode: "dns01", Issuer: "prod", ACMEEmail: "admin@jazo-groupe.fr"}
	got := Vars(cfg, "rg.fr-par.scw.cloud/jazo-lab/jazo/operator:v0.1.0", "rg.fr-par.scw.cloud/jazo-lab/jazo/api:v0.1.0")
	for k, v := range map[string]string{
		"JAZO_OPERATOR_IMAGE": "rg.fr-par.scw.cloud/jazo-lab/jazo/operator:v0.1.0",
		"JAZO_API_IMAGE":      "rg.fr-par.scw.cloud/jazo-lab/jazo/api:v0.1.0",
		"JAZO_PROFILE":        "cloud",
		"JAZO_DOMAIN":         "lab.jazo-groupe.fr",
		"JAZO_HTTPS_PORT":     "443",
		// Without :443, as the browser serialises window.location.origin.
		"JAZO_CONSOLE_ORIGIN":   "https://console.lab.jazo-groupe.fr",
		"JAZO_TLS_ISSUER":       "letsencrypt-prod",
		"JAZO_TLS_MODE":         "dns01",
		"JAZO_LB_IP":            "51.159.1.2",
		"JAZO_ACME_EMAIL":       "admin@jazo-groupe.fr",
		"JAZO_LB_ZONE":          "fr-par-2",
		"JAZO_LB_SOURCE_RANGES": `["0.0.0.0/0"]`,
	} {
		if got[k] != v {
			t.Errorf("%s=%q want %q", k, got[k], v)
		}
	}
	cfg.LoadBalancerZone, cfg.LoadBalancerSourceRanges = "nl-ams-1", []string{"203.0.113.0/24", "198.51.100.7/32"}
	got = Vars(cfg, "op", "api-img")
	if got["JAZO_LB_ZONE"] != "nl-ams-1" || got["JAZO_LB_SOURCE_RANGES"] != `["203.0.113.0/24","198.51.100.7/32"]` {
		t.Errorf("zone/ranges = %q %q", got["JAZO_LB_ZONE"], got["JAZO_LB_SOURCE_RANGES"])
	}
	// A configuration saved before these fields existed (state of an older
	// install, reused by jazo upgrade) keeps the former behaviour.
	cfg.LoadBalancerZone, cfg.LoadBalancerSourceRanges = "", nil
	got = Vars(cfg, "op", "api-img")
	if got["JAZO_LB_ZONE"] != "fr-par-2" || got["JAZO_LB_SOURCE_RANGES"] != `["0.0.0.0/0"]` {
		t.Errorf("fallback zone/ranges = %q %q", got["JAZO_LB_ZONE"], got["JAZO_LB_SOURCE_RANGES"])
	}
}

func TestVars_cost(t *testing.T) {
	for _, p := range []config.Profile{config.ProfileLocal, config.ProfileCloud} {
		cfg := config.Default(p)
		cfg.Cost = config.Cost{Currency: "EUR", GPUHour: 0.79, APIReferencePerMillionTokens: 0.75}
		got := Vars(cfg, "op", "api-img")
		for k, v := range map[string]string{"COST_GPU_HOUR": "0.79", "COST_API_REFERENCE_PER_MTOK": "0.75", "COST_CURRENCY": "EUR"} {
			if got[k] != v {
				t.Errorf("%s: %s=%q want %q", p, k, got[k], v)
			}
		}
		// The hourly price derived from the purchase, power and licence.
		cfg.Cost = config.Cost{Currency: "CHF", GPU: config.GPUCost{LicensePerYear: 4380}}
		if got := Vars(cfg, "op", "api-img"); got["COST_GPU_HOUR"] != "0.5" || got["COST_CURRENCY"] != "CHF" {
			t.Errorf("%s: COST_GPU_HOUR=%q COST_CURRENCY=%q, want 0.5 and CHF", p, got["COST_GPU_HOUR"], got["COST_CURRENCY"])
		}
		// A configuration recorded before the cost section existed.
		cfg.Cost = config.Cost{}
		got = Vars(cfg, "op", "api-img")
		for k, v := range map[string]string{"COST_GPU_HOUR": "0", "COST_API_REFERENCE_PER_MTOK": "0", "COST_CURRENCY": "EUR"} {
			if g, ok := got[k]; !ok || g != v {
				t.Errorf("%s: without cost section %s=%q want %q", p, k, g, v)
			}
		}
	}
}

func TestVars_spendLogRetention(t *testing.T) {
	for _, p := range []config.Profile{config.ProfileLocal, config.ProfileCloud} {
		cfg := config.Default(p)
		cfg.Audit.SpendLogRetentionDays = 7
		if got := Vars(cfg, "op", "api-img")["SPEND_LOG_RETENTION"]; got != "7" {
			t.Errorf("%s: SPEND_LOG_RETENTION = %q, want 7", p, got)
		}
		// A configuration recorded before the key existed.
		cfg.Audit = config.Audit{RetentionDays: 30}
		if got := Vars(cfg, "op", "api-img")["SPEND_LOG_RETENTION"]; got != "35" {
			t.Errorf("%s: SPEND_LOG_RETENTION without the key = %q, want 35", p, got)
		}
	}
}

func TestVars_auditRetention(t *testing.T) {
	for _, p := range []config.Profile{config.ProfileLocal, config.ProfileCloud} {
		cfg := config.Default(p)
		cfg.Audit.RetentionDays = 30
		if got := Vars(cfg, "op", "api-img")["AUDIT_RETENTION"]; got != "720h" {
			t.Errorf("%s: AUDIT_RETENTION = %q, want 720h", p, got)
		}
		// A configuration recorded before the audit section existed.
		cfg.Audit = config.Audit{}
		if got := Vars(cfg, "op", "api-img")["AUDIT_RETENTION"]; got != "8760h" {
			t.Errorf("%s: AUDIT_RETENTION without audit section = %q, want 8760h", p, got)
		}
	}
}

// An existing audit token is kept; a missing jazo-gateway copy is rebuilt
// from the value in place in jazo-monitoring, never from a new token.
func TestEnsure_auditTokenKeptAndCopied(t *testing.T) {
	const tok = "jzaud-0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab"
	cs := kubefake.NewSimpleClientset(secret("jazo-monitoring", AuditIngestSecret, map[string]string{"token": tok}))
	c := &kube.Client{Typed: cs}
	gen, _ := Generate()
	got, err := Ensure(context.Background(), c, gen)
	if err != nil {
		t.Fatal(err)
	}
	if got.AuditIngestToken != tok {
		t.Error("the existing audit token is not kept")
	}
	v, err := c.ReadSecretKey(context.Background(), "jazo-gateway", LiteLLMAuditSecret, "GENERIC_LOGGER_HEADERS")
	if err != nil || string(v) != "X-Jazo-Audit-Token="+tok {
		t.Errorf("jazo-gateway/%s is not derived from the jazo-monitoring token (%v)", LiteLLMAuditSecret, err)
	}
	// Deleted copy: recreated from jazo-monitoring on the next run.
	if err := cs.CoreV1().Secrets("jazo-gateway").Delete(context.Background(), LiteLLMAuditSecret, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	gen2, _ := Generate()
	if _, err := Ensure(context.Background(), c, gen2); err != nil {
		t.Fatal(err)
	}
	v, err = c.ReadSecretKey(context.Background(), "jazo-gateway", LiteLLMAuditSecret, "GENERIC_LOGGER_HEADERS")
	if err != nil || string(v) != "X-Jazo-Audit-Token="+tok {
		t.Errorf("recreated jazo-gateway/%s is not derived from the jazo-monitoring token (%v)", LiteLLMAuditSecret, err)
	}
}

// A jazo-gateway copy holding another token is refused, without printing
// either value.
func TestEnsure_conflictingAuditCopy(t *testing.T) {
	const tok, other = "jzaud-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "jzaud-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	cs := kubefake.NewSimpleClientset(
		secret("jazo-monitoring", AuditIngestSecret, map[string]string{"token": tok}),
		secret("jazo-gateway", LiteLLMAuditSecret, map[string]string{"GENERIC_LOGGER_HEADERS": "X-Jazo-Audit-Token=" + other}),
	)
	gen, _ := Generate()
	_, err := Ensure(context.Background(), &kube.Client{Typed: cs}, gen)
	if err == nil || !strings.Contains(err.Error(), "jazo-monitoring/"+AuditIngestSecret) || !strings.Contains(err.Error(), "supprimez jazo-gateway/"+LiteLLMAuditSecret) {
		t.Fatalf("expected a conflict naming both and telling to delete the jazo-gateway copy, got %v", err)
	}
	for _, v := range []string{tok, other, gen.AuditIngestToken} {
		if strings.Contains(err.Error(), v) {
			t.Fatalf("error prints a secret value: %v", err)
		}
	}
}
