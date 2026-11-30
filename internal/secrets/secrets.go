// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package secrets generates and installs the cluster secrets and variables
// that the GitOps manifests reference.
package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/cost"
	"jazo.ai/platform/internal/kube"
)

const (
	nsAuth       = "jazo-auth"
	nsGateway    = "jazo-gateway"
	nsMonitoring = "jazo-monitoring"
	nsModels     = "jazo-models"
	// nsChat is the namespace of Open WebUI. The operator exports ApiKey
	// Secrets into it: it is also applied by infra-controllers.
	nsChat = "jazo-chat"

	// ProductNamespace is the namespace of the jazo operator. A pod cannot
	// mount a Secret or ConfigMap of another namespace, so the operator reads
	// copies of litellm-secrets, keycloak-admin and jazo-cluster-vars there.
	ProductNamespace = "jazo-product"

	adminUser = "admin"
)

// ClusterSecrets holds the generated secret values of a cluster.
type ClusterSecrets struct {
	LiteLLMMasterKey        string
	LiteLLMSaltKey          string
	KeycloakAdminPassword   string
	GrafanaOIDCClientSecret string
	GrafanaAdminPassword    string
	// OpenWebUISecretKey signs the Open WebUI sessions and encrypts the OAuth
	// tokens it stores: it must stay stable across restarts.
	OpenWebUISecretKey        string
	OpenWebUIOIDCClientSecret string
	// OpenWebUIAdminPassword is the password of the local Open WebUI admin
	// created at the first start (WEBUI_ADMIN_*): it holds the "first
	// account" slot, so no SSO user becomes admin by arriving first. Password
	// sign-in is disabled: the account cannot log in.
	OpenWebUIAdminPassword string
	// PlatformMCPToken is the bearer token of the operator's read-only MCP
	// server jazo-platform (Secret jazo-product/jazo-platform-mcp, mounted by
	// the operator, which also hands it to Open WebUI as a tool server token).
	PlatformMCPToken string
	// AuditIngestToken authenticates LiteLLM to the audit collector (header
	// X-Jazo-Audit-Token): Secret jazo-monitoring/jazo-audit-ingest, read by
	// the collector, and its jazo-gateway copy litellm-audit, read by LiteLLM.
	AuditIngestToken string
}

// PlatformMCPSecret is the Secret of ProductNamespace holding PlatformMCPToken
// under the key "token".
const PlatformMCPSecret = "jazo-platform-mcp"

// AuditIngestSecret is the Secret of jazo-monitoring holding AuditIngestToken
// under the key "token" (environment JAZO_AUDIT_TOKEN of the collector).
const AuditIngestSecret = "jazo-audit-ingest"

// LiteLLMAuditSecret is the Secret of jazo-gateway holding the header that
// LiteLLM adds to its audit posts (GENERIC_LOGGER_HEADERS); it is always
// derived from AuditIngestSecret.
const LiteLLMAuditSecret = "litellm-audit"

// auditTokenHeader is the header the collector requires
// (components/audit/collector-config.yaml).
const auditTokenHeader = "X-Jazo-Audit-Token"

// OpenWebUIAdminEmail is the e-mail of the local Open WebUI admin (Secret
// jazo-chat/openwebui-admin); never the e-mail of a Keycloak user.
const OpenWebUIAdminEmail = "openwebui-bootstrap@jazo.local"

// RandomToken returns prefix followed by the hex encoding of nbytes random bytes.
func RandomToken(prefix string, nbytes int) (string, error) {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}
	return prefix + hex.EncodeToString(b), nil
}

// Generate creates a fresh set of secret values.
func Generate() (*ClusterSecrets, error) {
	var s ClusterSecrets
	for _, f := range []struct {
		dst    *string
		prefix string
		n      int
	}{
		{&s.LiteLLMMasterKey, "sk-jazo-", 16},
		{&s.LiteLLMSaltKey, "", 32},
		{&s.KeycloakAdminPassword, "", 16},
		{&s.GrafanaOIDCClientSecret, "", 24},
		{&s.GrafanaAdminPassword, "", 16},
		{&s.OpenWebUISecretKey, "", 32},
		{&s.OpenWebUIOIDCClientSecret, "", 24},
		{&s.OpenWebUIAdminPassword, "", 24},
		{&s.PlatformMCPToken, "jzmcp-", 32},
		{&s.AuditIngestToken, "jzaud-", 32},
	} {
		v, err := RandomToken(f.prefix, f.n)
		if err != nil {
			return nil, err
		}
		*f.dst = v
	}
	return &s, nil
}

// Ensure creates the namespaces and Secrets, never overwriting existing ones,
// and returns the values actually in place.
func Ensure(ctx context.Context, c *kube.Client, gen *ClusterSecrets) (*ClusterSecrets, error) {
	for _, ns := range []string{nsAuth, nsGateway, nsMonitoring, nsModels, ProductNamespace, nsChat} {
		if err := c.EnsureNamespace(ctx, ns); err != nil {
			return nil, err
		}
	}
	out := *gen

	ensure := func(ns, name string, data map[string][]byte) (map[string][]byte, error) {
		existing, created, err := c.EnsureSecret(ctx, ns, name, data)
		if err != nil {
			return nil, fmt.Errorf("secret %s/%s: %w", ns, name, err)
		}
		if created {
			return data, nil
		}
		return existing, nil
	}

	// ensureCopy creates the jazo-product copy of the Secret ns/name holding
	// data (the values in place, possibly a subset of its keys) and refuses a
	// copy whose value of one of these keys has drifted; other keys of an
	// existing copy are ignored.
	ensureCopy := func(ns, name string, data map[string][]byte) error {
		got, err := ensure(ProductNamespace, name, data)
		if err != nil {
			return err
		}
		for k, v := range data {
			if !bytes.Equal(got[k], v) {
				return fmt.Errorf("les secrets %s/%s et %s/%s ont des valeurs différentes ; supprimez %s/%s pour le recopier", ns, name, ProductNamespace, name, ProductNamespace, name)
			}
		}
		return nil
	}

	got, err := ensure(nsGateway, "litellm-secrets", map[string][]byte{
		"LITELLM_MASTER_KEY": []byte(gen.LiteLLMMasterKey),
		"LITELLM_SALT_KEY":   []byte(gen.LiteLLMSaltKey),
	})
	if err != nil {
		return nil, err
	}
	out.LiteLLMMasterKey = string(got["LITELLM_MASTER_KEY"])
	out.LiteLLMSaltKey = string(got["LITELLM_SALT_KEY"])
	// The operator only needs the master key: the salt key stays in jazo-gateway.
	if err := ensureCopy(nsGateway, "litellm-secrets", map[string][]byte{"LITELLM_MASTER_KEY": got["LITELLM_MASTER_KEY"]}); err != nil {
		return nil, err
	}

	got, err = ensure(nsAuth, "keycloak-admin", map[string][]byte{
		"username": []byte(adminUser),
		"password": []byte(gen.KeycloakAdminPassword),
	})
	if err != nil {
		return nil, err
	}
	out.KeycloakAdminPassword = string(got["password"])
	if err := ensureCopy(nsAuth, "keycloak-admin", got); err != nil {
		return nil, err
	}

	// ensureShared creates the Secret name holding the client secret in nsA,
	// then in nsB from the value in place in nsA, and refuses two different
	// values (never printed). nsA is the reference: Keycloak reads it (realm
	// import, Job openwebui-oidc-client), so the fix is to delete the nsB copy.
	ensureShared := func(name, nsA, nsB string, value string) (string, error) {
		gotA, err := ensure(nsA, name, map[string][]byte{"client-secret": []byte(value)})
		if err != nil {
			return "", err
		}
		gotB, err := ensure(nsB, name, map[string][]byte{"client-secret": gotA["client-secret"]})
		if err != nil {
			return "", err
		}
		if !bytes.Equal(gotA["client-secret"], gotB["client-secret"]) {
			return "", fmt.Errorf("les secrets %s/%s et %s/%s ont des valeurs différentes ; supprimez %s/%s pour le recopier depuis %s/%s", nsA, name, nsB, name, nsB, name, nsA, name)
		}
		return string(gotA["client-secret"]), nil
	}

	if out.GrafanaOIDCClientSecret, err = ensureShared("grafana-oidc-client", nsAuth, nsMonitoring, gen.GrafanaOIDCClientSecret); err != nil {
		return nil, err
	}

	got, err = ensure(nsMonitoring, "grafana-admin", map[string][]byte{
		"admin-user":     []byte(adminUser),
		"admin-password": []byte(gen.GrafanaAdminPassword),
	})
	if err != nil {
		return nil, err
	}
	out.GrafanaAdminPassword = string(got["admin-password"])

	// Open WebUI (jazo-chat) and its Keycloak client (jazo-auth: realm
	// import and the Job openwebui-oidc-client).
	got, err = ensure(nsChat, "openwebui-secret", map[string][]byte{
		"WEBUI_SECRET_KEY": []byte(gen.OpenWebUISecretKey),
	})
	if err != nil {
		return nil, err
	}
	out.OpenWebUISecretKey = string(got["WEBUI_SECRET_KEY"])
	if out.OpenWebUIOIDCClientSecret, err = ensureShared("openwebui-oidc-client", nsAuth, nsChat, gen.OpenWebUIOIDCClientSecret); err != nil {
		return nil, err
	}
	got, err = ensure(nsChat, "openwebui-admin", map[string][]byte{
		"WEBUI_ADMIN_EMAIL":    []byte(OpenWebUIAdminEmail),
		"WEBUI_ADMIN_PASSWORD": []byte(gen.OpenWebUIAdminPassword),
	})
	if err != nil {
		return nil, err
	}
	out.OpenWebUIAdminPassword = string(got["WEBUI_ADMIN_PASSWORD"])

	got, err = ensure(ProductNamespace, PlatformMCPSecret, map[string][]byte{"token": []byte(gen.PlatformMCPToken)})
	if err != nil {
		return nil, err
	}
	out.PlatformMCPToken = string(got["token"])

	// Audit journal: the collector reads the token in jazo-monitoring;
	// LiteLLM reads the header built from it in jazo-gateway. The copy is
	// always derived from the value in place in jazo-monitoring.
	got, err = ensure(nsMonitoring, AuditIngestSecret, map[string][]byte{"token": []byte(gen.AuditIngestToken)})
	if err != nil {
		return nil, err
	}
	out.AuditIngestToken = string(got["token"])
	header := []byte(auditTokenHeader + "=" + out.AuditIngestToken)
	got, err = ensure(nsGateway, LiteLLMAuditSecret, map[string][]byte{"GENERIC_LOGGER_HEADERS": header})
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(got["GENERIC_LOGGER_HEADERS"], header) {
		return nil, fmt.Errorf("les secrets %s/%s et %s/%s ne portent pas le même jeton d'audit ; supprimez %s/%s pour le recopier depuis %s/%s",
			nsMonitoring, AuditIngestSecret, nsGateway, LiteLLMAuditSecret, nsGateway, LiteLLMAuditSecret, nsMonitoring, AuditIngestSecret)
	}

	return &out, nil
}

// Vars returns the cluster variables written to the jazo-cluster-vars ConfigMap.
// operatorImage is the operator image reference as pulled from inside the
// cluster (for example "k3d-jazo-registry:5000/jazo/operator:<tag>"); apiImage
// is the jazo-api image reference, likewise (".../jazo/api:<tag>"), named by
// platform-core/product/api only.
//
// JAZO_TLS_ISSUER, JAZO_TLS_MODE, JAZO_LB_IP, JAZO_LB_ZONE,
// JAZO_LB_SOURCE_RANGES and JAZO_ACME_EMAIL are only
// rendered by the cloud profile (clusters/cloud, infrastructure/configs/cloud-*);
// they are present, with placeholder values, in every profile so that every
// ${NAME} of platform-core is a key. The cloud installer sets them from
// jazo.yaml. JAZO_TLS_MODE (http01 or dns01) selects the infra-configs
// directory cloud-<mode>. JAZO_LB_SOURCE_RANGES is a JSON list that Flux
// substitutes into a scalar position, where it parses as a YAML sequence.
func Vars(cfg *config.Config, operatorImage, apiImage string) map[string]string {
	vars := map[string]string{
		"JAZO_OPERATOR_IMAGE": operatorImage,
		"JAZO_API_IMAGE":      apiImage,
		"JAZO_CLUSTER_NAME":   cfg.Name,
		"JAZO_PROFILE":        string(cfg.Profile),
		"JAZO_DOMAIN":         cfg.Domain,
		"JAZO_HTTPS_PORT":     strconv.Itoa(cfg.Ports.HTTPS),
		// The origin of the console as a browser serialises it
		// (window.location.origin: no :443), for the redirect, post-logout
		// and web-origin values of the Keycloak client jazo-console, which
		// Keycloak compares as strings with what the console sends.
		"JAZO_CONSOLE_ORIGIN":   cfg.BaseURL("console"),
		"JAZO_ALLOW_INTERNET":   strconv.FormatBool(cfg.AllowInternet),
		"JAZO_TLS_ISSUER":       "letsencrypt-staging",
		"JAZO_TLS_MODE":         "http01",
		"JAZO_LB_IP":            "",
		"JAZO_ACME_EMAIL":       "",
		"JAZO_LB_ZONE":          config.DefaultLoadBalancerZone,
		"JAZO_LB_SOURCE_RANGES": sourceRanges(config.DefaultLoadBalancerSourceRanges),
		// Loki retention_period (components/audit/loki.yaml).
		"AUDIT_RETENTION": strconv.Itoa(cfg.AuditRetentionDays()*24) + "h",
		// Retention of LiteLLM's spend logs, in days (CronJob
		// components/litellm/spend-log-purge.yaml, D32).
		"SPEND_LOG_RETENTION": strconv.Itoa(cfg.SpendLogRetentionDays()),
		// Cost model (components/monitoring/configs/rules-cost.yaml): decimal
		// numbers with a point, 0 when not set. The currency is read by the
		// Deployment jazo-api (--cost-currency, labels the amounts of its
		// metrics routes) and is published for the console (J3c).
		"COST_GPU_HOUR":               decimal(cost.GPUHour(cfg.Cost)),
		"COST_API_REFERENCE_PER_MTOK": decimal(cfg.Cost.APIReferencePerMillionTokens),
		"COST_CURRENCY":               cfg.CostCurrency(),
	}
	if cfg.Profile == config.ProfileCloud {
		vars["JAZO_TLS_ISSUER"] = cfg.ClusterIssuer()
		vars["JAZO_TLS_MODE"] = cfg.TLS.Mode
		vars["JAZO_LB_IP"] = cfg.LoadBalancerIP
		vars["JAZO_ACME_EMAIL"] = cfg.TLS.ACMEEmail
		// Empty in a configuration saved before these fields existed.
		if cfg.LoadBalancerZone != "" {
			vars["JAZO_LB_ZONE"] = cfg.LoadBalancerZone
		}
		if len(cfg.LoadBalancerSourceRanges) > 0 {
			vars["JAZO_LB_SOURCE_RANGES"] = sourceRanges(cfg.LoadBalancerSourceRanges)
		}
	}
	return vars
}

// decimal renders v in PromQL-ready decimal notation (0.79, never 7.9e-01).
func decimal(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// sourceRanges renders CIDRs as a JSON list (["a/n","b/m"]).
func sourceRanges(r []string) string {
	b, _ := json.Marshal(r) //nolint:errchkjson // a []string always marshals
	return string(b)
}
