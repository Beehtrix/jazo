// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	corev1 "k8s.io/api/core/v1"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/state"
)

const (
	cloudRegistry = "rg.fr-par.scw.cloud/jazo-lab"
	cloudLBIP     = "51.159.1.2"
)

// newCloudHarness is the harness on the cloud profile: a provided amd64
// cluster whose load balancer has the reserved IP, a private registry.
func newCloudHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	cfg := config.Default(config.ProfileCloud)
	cfg.Kubeconfig = filepath.Join(t.TempDir(), "lab-kubeconfig")
	cfg.Domain, cfg.LoadBalancerIP = "lab.jazo-groupe.fr", cloudLBIP
	cfg.Registry.Host, cfg.Registry.Namespace = "rg.fr-par.scw.cloud", "jazo-lab"
	cfg.TLS.ACMEEmail = "admin@jazo-groupe.fr"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	h.inst.Cfg = cfg
	h.kube.arch = "amd64"
	h.kube.lbFound, h.kube.lbIP = true, cloudLBIP
	h.inst.Deps.LBWait = LBWait{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}
	t.Setenv("SCW_SECRET_KEY", "s3cret")
	return h
}

func (h *harness) run(t *testing.T) {
	t.Helper()
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
}

func basic(t *testing.T, a authn.Authenticator) authn.Basic {
	t.Helper()
	b, ok := a.(*authn.Basic)
	if !ok {
		t.Fatalf("auth = %#v, want *authn.Basic", a)
	}
	return *b
}

func TestRun_cloudSkipsK3dAndUsesRegistryAuth(t *testing.T) {
	h := newCloudHarness(t)
	h.run(t)
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "k3d.") {
			t.Errorf("k3d called in cloud: %s", c)
		}
	}
	if !contains(h.rec.calls, "kube.New lab-kubeconfig") {
		t.Errorf("provided kubeconfig not used: %v", h.rec.calls)
	}
	for _, ref := range []string{cloudRegistry + "/jazo/operator:v0.1.0", cloudRegistry + "/jazo/platform-core:v0.1.0"} {
		a, ok := h.auths[ref]
		if !ok {
			t.Fatalf("%s not pushed: %v", ref, h.rec.calls)
		}
		if b := basic(t, a); b.Username != "nologin" || b.Password != "s3cret" {
			t.Errorf("%s pushed with %+v", ref, b)
		}
	}
	src := h.inst.Deps.Flux.(*fakeFlux).sources[0]
	if src.URL != "oci://"+cloudRegistry+"/jazo/platform-core" || src.Insecure || src.SecretRef != "jazo-registry" || src.Path != "./clusters/cloud" {
		t.Errorf("bootstrap source = %+v", src)
	}
	vars := h.kube.configMaps["flux-system/jazo-cluster-vars"]
	for k, v := range map[string]string{
		"JAZO_OPERATOR_IMAGE": cloudRegistry + "/jazo/operator:v0.1.0",
		"JAZO_HTTPS_PORT":     "443",
		"JAZO_CONSOLE_ORIGIN": "https://console.lab.jazo-groupe.fr",
		"JAZO_TLS_MODE":       "http01",
		"JAZO_TLS_ISSUER":     "letsencrypt-staging",
		"JAZO_LB_IP":          cloudLBIP,
		"JAZO_ACME_EMAIL":     "admin@jazo-groupe.fr",
		"JAZO_PROFILE":        "cloud",
	} {
		if vars[k] != v {
			t.Errorf("%s = %q, want %q", k, vars[k], v)
		}
	}
	out := h.out.String()
	for _, s := range []string{
		"[2/9] Registre " + cloudRegistry + " : ignorée (profil cloud : registre fourni)",
		"[3/9] Cluster jazo : ignorée (profil cloud : cluster fourni, kubeconfig ",
		"https://api.lab.jazo-groupe.fr\n",
		"https://grafana.lab.jazo-groupe.fr\n",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, ":443") || strings.Contains(out, ":8443") {
		t.Errorf("endpoints carry a port:\n%s", out)
	}
	if strings.Contains(out, "s3cret") {
		t.Errorf("output leaks the registry password:\n%s", out)
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Profile != "cloud" || saved.Domain != "lab.jazo-groupe.fr" || saved.Registry != cloudRegistry ||
		saved.Kubeconfig != h.inst.Cfg.Kubeconfig || saved.Endpoints["api"] != "https://api.lab.jazo-groupe.fr" {
		t.Errorf("saved state = %+v", saved)
	}
	raw, err := os.ReadFile(filepath.Join(state.Dir("jazo"), "cluster.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s3cret") || !strings.Contains(string(raw), "passwordEnv: SCW_SECRET_KEY") {
		t.Errorf("cluster.yaml must name the variable, never the password:\n%s", raw)
	}
}

func TestRun_cloudFailsWithoutRegistryPassword(t *testing.T) {
	h := newCloudHarness(t)
	t.Setenv("SCW_SECRET_KEY", "")
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "étape 5/9") || !strings.Contains(err.Error(), "SCW_SECRET_KEY") {
		t.Fatalf("err = %v", err)
	}
	if len(h.auths) != 0 {
		t.Errorf("pushed without credentials: %v", h.rec.calls)
	}
}

// pullSecret returns the credentials of host in the dockerconfigjson Secret ns/jazo-registry.
func (h *harness) pullSecret(t *testing.T, ns string) (user, password, auth string) {
	t.Helper()
	s, ok := h.kube.credSecrets[ns+"/jazo-registry"]
	if !ok {
		t.Fatalf("no Secret %s/jazo-registry: %v", ns, h.rec.calls)
	}
	if s.typ != corev1.SecretTypeDockerConfigJson {
		t.Errorf("%s/jazo-registry type = %s", ns, s.typ)
	}
	var cfg struct {
		Auths map[string]struct{ Username, Password, Auth string }
	}
	if err := json.Unmarshal(s.data[corev1.DockerConfigJsonKey], &cfg); err != nil {
		t.Fatal(err)
	}
	e, ok := cfg.Auths["rg.fr-par.scw.cloud"]
	if !ok {
		t.Fatalf("%s/jazo-registry has no entry for rg.fr-par.scw.cloud: %s", ns, s.data[corev1.DockerConfigJsonKey])
	}
	return e.Username, e.Password, e.Auth
}

func TestRun_cloudCreatesPullSecretsInEveryNamespace(t *testing.T) {
	h := newCloudHarness(t)
	h.run(t)
	for _, ns := range []string{"flux-system", "jazo-product", "jazo-console"} {
		u, p, a := h.pullSecret(t, ns)
		if u != "nologin" || p != "s3cret" || a != "bm9sb2dpbjpzM2NyZXQ=" {
			t.Errorf("%s/jazo-registry = %s/%s/%s", ns, u, p, a)
		}
		if !strings.Contains(h.out.String(), "Secret "+ns+"/jazo-registry (registre rg.fr-par.scw.cloud) : créé") {
			t.Errorf("output lacks the creation of %s/jazo-registry:\n%s", ns, h.out)
		}
	}
	// The secrets precede the variables and the bootstrap: Flux pulls with them.
	idx := func(prefix string) int {
		for i, c := range h.rec.calls {
			if strings.HasPrefix(c, prefix) {
				return i
			}
		}
		return -1
	}
	if s, b := idx("kube.ApplyCredentialSecret flux-system/jazo-registry"), idx("flux.Bootstrap"); s < 0 || s > b {
		t.Errorf("pull secret applied at %d, bootstrap at %d", s, b)
	}
	if _, ok := h.kube.credSecrets["cert-manager/scaleway-dns"]; ok {
		t.Error("DNS-01 secret created in http01")
	}
}

// TestRun_cloudPullAuthKeepsPushKeyOutOfCluster: with registry.pullAuth the
// in-cluster pull Secrets hold the read-only key of its file, the pushes keep
// the password of registry.auth.passwordEnv, which is written nowhere in the
// cluster; the pull key never serves a push.
func TestRun_cloudPullAuthKeepsPushKeyOutOfCluster(t *testing.T) {
	h := newCloudHarness(t)
	pull := filepath.Join(t.TempDir(), "pull-credentials")
	if err := os.WriteFile(pull, []byte("SCW_ACCESS_KEY=SCWPULLACCESS\nSCW_SECRET_KEY=pull-s3cret\nSCW_DEFAULT_PROJECT_ID=p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.inst.Cfg.Registry.PullAuth = config.RegistryPullAuth{User: "nologin", CredentialsFile: pull}
	h.run(t)
	for _, ns := range []string{"flux-system", "jazo-product"} {
		if u, p, _ := h.pullSecret(t, ns); u != "nologin" || p != "pull-s3cret" {
			t.Errorf("%s/jazo-registry = %s / %s, want the pull key", ns, u, p)
		}
		if !strings.Contains(h.out.String(), "Secret "+ns+"/jazo-registry (registre rg.fr-par.scw.cloud, clé de tirage "+pull+") : créé") {
			t.Errorf("output lacks the pull key origin for %s:\n%s", ns, h.out)
		}
	}
	if len(h.auths) == 0 {
		t.Fatal("nothing pushed")
	}
	for ref, a := range h.auths {
		if b := basic(t, a); b.Password != "s3cret" {
			t.Errorf("%s pushed with %q, want the push password (never the pull key)", ref, b.Password)
		}
	}
	pushB64 := base64.StdEncoding.EncodeToString([]byte("nologin:s3cret"))
	for key, s := range h.kube.credSecrets {
		for k, v := range s.data {
			if strings.Contains(string(v), `"s3cret"`) || strings.Contains(string(v), pushB64) || string(v) == "s3cret" {
				t.Errorf("Secret %s key %s holds the push password", key, k)
			}
		}
	}
	for key, cm := range h.kube.configMaps {
		for k, v := range cm {
			if strings.Contains(v, "s3cret") && !strings.Contains(v, "pull-s3cret") {
				t.Errorf("ConfigMap %s key %s holds the push password", key, k)
			}
		}
	}
	if out := h.out.String(); strings.Contains(out, "s3cret") || strings.Contains(out, "SCWPULLACCESS") {
		t.Errorf("output leaks a key:\n%s", out)
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Config == nil || saved.Config.Registry.PullAuth.CredentialsFile != pull {
		t.Errorf("state does not record pullAuth (jazo upgrade would write the push key): %+v", saved.Config)
	}
}

// TestRun_cloudPullAuthMissingFileFails: an unreadable pull key file stops
// the install before anything is written to the cluster.
func TestRun_cloudPullAuthMissingFileFails(t *testing.T) {
	h := newCloudHarness(t)
	h.inst.Cfg.Registry.PullAuth = config.RegistryPullAuth{User: "nologin", CredentialsFile: filepath.Join(t.TempDir(), "absent")}
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "tirage du registre") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := h.kube.credSecrets["flux-system/jazo-registry"]; ok {
		t.Error("pull secret written with the push key as a fallback")
	}
}

// TestRun_cloudUpdatesRotatedRegistrySecret: the registry key expired and
// was rotated; re-running the install rewrites the pull secrets from the
// environment so that Flux and the operator pull again (Review Focus 4).
func TestRun_cloudUpdatesRotatedRegistrySecret(t *testing.T) {
	h := newCloudHarness(t)
	h.run(t)
	t.Setenv("SCW_SECRET_KEY", "rotated")
	h.out.Reset()
	h.run(t)
	for _, ns := range []string{"flux-system", "jazo-product"} {
		if _, p, _ := h.pullSecret(t, ns); p != "rotated" {
			t.Errorf("%s/jazo-registry still holds the old password", ns)
		}
		if !strings.Contains(h.out.String(), "Secret "+ns+"/jazo-registry (registre rg.fr-par.scw.cloud) : mis à jour") {
			t.Errorf("output lacks the update of %s/jazo-registry:\n%s", ns, h.out)
		}
	}
	if b := basic(t, h.auths[cloudRegistry+"/jazo/platform-core:v0.1.0"]); b.Password != "rotated" {
		t.Errorf("re-run pushed with the old password")
	}
	if strings.Contains(h.out.String(), "rotated") {
		t.Errorf("output leaks the password:\n%s", h.out)
	}
	h.out.Reset()
	h.run(t)
	if !strings.Contains(h.out.String(), "Secret flux-system/jazo-registry (registre rg.fr-par.scw.cloud) : inchangé") {
		t.Errorf("unchanged secret not reported:\n%s", h.out)
	}
}

// TestRun_cloudPushesNodeArchImage: the Kapsule nodes are amd64 while the
// developer's Mac is arm64; the pushed operator image follows the nodes
// (Review Focus 5).
func TestRun_cloudPushesNodeArchImage(t *testing.T) {
	h := newCloudHarness(t)
	h.run(t)
	if !contains(h.rec.calls, "operatorBinary amd64") {
		t.Errorf("binary not chosen from the node architecture: %v", h.rec.calls)
	}
	img, ok := h.pushed[cloudRegistry+"/jazo/operator:v0.1.0"]
	if !ok {
		t.Fatalf("operator image not pushed: %v", h.rec.calls)
	}
	cf, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	if cf.OS != "linux" || cf.Architecture != "amd64" {
		t.Errorf("image platform = %s/%s, want linux/amd64", cf.OS, cf.Architecture)
	}
	if !strings.Contains(h.out.String(), "opérateur linux/amd64 : "+cloudRegistry+"/jazo/operator@sha256:") {
		t.Errorf("output lacks the pushed image:\n%s", h.out)
	}
	if !contains(h.rec.calls, "apiBinary amd64") {
		t.Errorf("API binary not chosen from the node architecture: %v", h.rec.calls)
	}
	api, ok := h.pushed[cloudRegistry+"/jazo/api:v0.1.0"]
	if !ok {
		t.Fatalf("API image not pushed: %v", h.rec.calls)
	}
	if cf, err := api.ConfigFile(); err != nil || cf.OS != "linux" || cf.Architecture != "amd64" {
		t.Errorf("API image platform = %v %v, want linux/amd64", cf, err)
	}
}

// TestRun_cloudFailsWhenLBIPMismatch: the load balancer did not get the
// reserved IP (wrong zone, say): the install fails with an explicit message
// instead of a silent Let's Encrypt failure (Review Focus 1).
func TestRun_cloudFailsWhenLBIPMismatch(t *testing.T) {
	for _, tc := range []struct {
		name, ip, want string
		found          bool
	}{
		{"other IP", "51.159.9.9", "le load balancer n'a pas l'IP attendue 51.159.1.2 (obtenue : 51.159.9.9)", true},
		{"pending", "", "le load balancer n'a pas l'IP attendue 51.159.1.2 (obtenue : aucune)", true},
		{"no service", "", "le load balancer n'a pas l'IP attendue 51.159.1.2 (obtenue : aucune)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newCloudHarness(t)
			h.kube.lbFound, h.kube.lbIP = tc.found, tc.ip
			_, err := h.inst.Run(context.Background())
			if err == nil || !strings.Contains(err.Error(), "étape 8/9") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v", err)
			}
			for _, c := range h.rec.calls {
				if strings.HasPrefix(c, "kube.Apply Tenant") {
					t.Error("step 9 ran after the load balancer failure")
				}
			}
		})
	}
}

func TestRun_cloudLBErrorShowsLastReadError(t *testing.T) {
	h := newCloudHarness(t)
	h.kube.lbFound, h.kube.lbErr = false, errors.New("services is forbidden")
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "(obtenue : aucune)") || !strings.Contains(err.Error(), "dernière erreur de lecture du Service : services is forbidden") {
		t.Fatalf("err = %v", err)
	}
}

func TestRun_localStateHasNoRegistry(t *testing.T) {
	h := newHarness(t)
	h.run(t)
	st, err := state.Load("jazo")
	if err != nil || st.Registry != "" {
		t.Fatalf("local state registry = %q, %v", st.Registry, err)
	}
}

// TestLoadBalancerWatch_failsFastDuringReconciliation: while Flux
// reconciles, a wrong IP stops the wait at once, a pending one after the
// timeout.
func TestLoadBalancerWatch_failsFastDuringReconciliation(t *testing.T) {
	h := newCloudHarness(t)
	r := &run{Installer: h.inst, kube: h.kube}
	h.kube.lbIP = "51.159.9.9"
	if err := r.loadBalancerWatch(context.Background())(nil); err == nil || !strings.Contains(err.Error(), "obtenue : 51.159.9.9") {
		t.Fatalf("mismatch: err = %v", err)
	}
	h.kube.lbIP = cloudLBIP
	if err := r.loadBalancerWatch(context.Background())(nil); err != nil {
		t.Fatalf("expected IP: err = %v", err)
	}
	h.kube.lbIP = ""
	clk := &clock{t: time.Unix(1_700_000_000, 0), step: 40 * time.Millisecond}
	h.inst.Deps.Now = clk.now
	watch := r.loadBalancerWatch(context.Background())
	if err := watch([]flux.Status{}); err != nil {
		t.Fatalf("first pending poll: %v", err)
	}
	if err := watch(nil); err != nil {
		t.Fatalf("pending within the timeout: %v", err)
	}
	if err := watch(nil); err == nil || !strings.Contains(err.Error(), "obtenue : aucune") {
		t.Fatalf("pending past the timeout: err = %v", err)
	}
}

func TestRun_cloudDNS01CreatesWebhookSecret(t *testing.T) {
	h := newCloudHarness(t)
	creds := filepath.Join(t.TempDir(), "app-credentials")
	if err := os.WriteFile(creds, []byte("SCW_ACCESS_KEY=SCWDNSACCESS\nSCW_SECRET_KEY=dns-s3cret\nSCW_DEFAULT_PROJECT_ID=p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.inst.Cfg.TLS.Mode, h.inst.Cfg.DNS.CredentialsFile = config.TLSModeDNS01, creds
	h.run(t)
	s, ok := h.kube.credSecrets["cert-manager/scaleway-dns"]
	if !ok {
		t.Fatalf("no Secret cert-manager/scaleway-dns: %v", h.rec.calls)
	}
	if string(s.data["SCW_ACCESS_KEY"]) != "SCWDNSACCESS" || string(s.data["SCW_SECRET_KEY"]) != "dns-s3cret" || len(s.data) != 2 {
		t.Errorf("scaleway-dns = %q", s.data)
	}
	if h.kube.configMaps["flux-system/jazo-cluster-vars"]["JAZO_TLS_MODE"] != "dns01" {
		t.Error("JAZO_TLS_MODE not dns01")
	}
	out := h.out.String()
	if strings.Contains(out, "dns-s3cret") || strings.Contains(out, "SCWDNSACCESS") {
		t.Errorf("output leaks the DNS key:\n%s", out)
	}
	if !strings.Contains(out, "Secret cert-manager/scaleway-dns (DNS-01, depuis "+creds+") : créé") {
		t.Errorf("output lacks the DNS secret:\n%s", out)
	}
}

// TestRun_cloudStagingUsesStagingCA: Let's Encrypt staging certificates are
// not publicly trusted; the installer trusts the embedded staging roots
// (only them) to check the admin key, and the system roots in prod.
func TestRun_cloudStagingUsesStagingCA(t *testing.T) {
	var cas [][]byte
	wrap := func(h *harness) {
		next := h.inst.Deps.LiteLLM
		h.inst.Deps.LiteLLM = func(baseURL, key string, ca []byte) (litellmAPI, error) {
			if baseURL != "https://api.lab.jazo-groupe.fr" {
				t.Errorf("LiteLLM reached at %s", baseURL)
			}
			cas = append(cas, ca)
			return next(baseURL, key, ca)
		}
	}

	h := newCloudHarness(t)
	wrap(h)
	h.run(t)
	if len(cas) == 0 || string(cas[0]) != string(letsEncryptStagingPEM) {
		t.Fatalf("admin key not checked with the staging roots")
	}
	names := map[string]bool{}
	rest := letsEncryptStagingPEM
	for {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		names[c.Subject.CommonName] = c.IsCA
	}
	if !names["(STAGING) Pretend Pear X1"] || !names["(STAGING) Bogus Broccoli X2"] || len(names) != 2 {
		t.Errorf("embedded roots = %v", names)
	}
	ca, err := os.ReadFile(filepath.Join(h.dir, "ca.crt"))
	if err != nil || string(ca) != string(letsEncryptStagingPEM) {
		t.Errorf("ca.crt = %d bytes, %v", len(ca), err)
	}
	if contains(h.rec.calls, "kube.ReadSecretKey cert-manager/jazo-local-ca tls.crt") {
		t.Error("the local CA is read in cloud")
	}
	if !strings.Contains(h.out.String(), "--cacert "+filepath.Join(h.dir, "ca.crt")) {
		t.Errorf("example lacks --cacert:\n%s", h.out)
	}

	cas = nil
	h = newCloudHarness(t)
	wrap(h)
	h.inst.Cfg.TLS.Issuer = config.TLSIssuerProd
	h.run(t)
	if len(cas) == 0 || cas[0] != nil {
		t.Errorf("prod must use the system roots, got CA %q", cas)
	}
	if h.kube.configMaps["flux-system/jazo-cluster-vars"]["JAZO_TLS_ISSUER"] != "letsencrypt-prod" {
		t.Error("JAZO_TLS_ISSUER not letsencrypt-prod")
	}
	if strings.Contains(h.out.String(), "--cacert") {
		t.Errorf("prod example carries --cacert:\n%s", h.out)
	}
	st, _ := state.Load("jazo")
	if st.CACertPath != "" {
		t.Errorf("prod state CACertPath = %q", st.CACertPath)
	}
}

func TestUpgrade_cloudPushesWithRegistryAuth(t *testing.T) {
	h := newCloudHarness(t)
	h.run(t)
	st, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	cfg := ConfigFromState(st)
	if cfg.Profile != config.ProfileCloud || cfg.RegistryPath() != cloudRegistry || cfg.LoadBalancerIP != cloudLBIP {
		t.Fatalf("ConfigFromState = %+v", cfg)
	}
	h.inst.Cfg, h.inst.Version = cfg, "v0.2.0"
	t.Setenv("SCW_SECRET_KEY", "rotated")
	h.rec.calls = nil
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	if !contains(h.rec.calls, "kube.New lab-kubeconfig") {
		t.Errorf("upgrade did not use the provided kubeconfig: %v", h.rec.calls)
	}
	if b := basic(t, h.auths[cloudRegistry+"/jazo/platform-core:v0.2.0"]); b.Password != "rotated" {
		t.Errorf("upgrade pushed with %+v", b)
	}
	if _, p, _ := h.pullSecret(t, "flux-system"); p != "rotated" {
		t.Error("upgrade did not update the pull secret")
	}
	srcs := h.inst.Deps.Flux.(*fakeFlux).sources
	if s := srcs[len(srcs)-1]; s.URL != "oci://"+cloudRegistry+"/jazo/platform-core" || s.Tag != "v0.2.0" || s.SecretRef != "jazo-registry" {
		t.Errorf("upgrade bootstrap = %+v", s)
	}

	// Same version, platform up to date, key rotated again: the credential
	// Secrets follow, nothing else changes (no variables, no bootstrap).
	h.kube.rootRevision = "v0.2.0@" + h.artifactDigest
	t.Setenv("SCW_SECRET_KEY", "rotated-again")
	h.rec.calls, h.out = nil, &bytes.Buffer{}
	h.inst.Deps.Out = h.out
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("same-version Upgrade: %v\n%s", err, h.out)
	}
	for _, c := range h.rec.calls {
		// The only kube.Ensure* call allowed is kube.EnsureSecrets (step 1,
		// before the publication, which creates only the missing Secrets).
		if strings.HasPrefix(c, "flux.Bootstrap") || (strings.HasPrefix(c, "kube.Ensure") && c != "kube.EnsureSecrets") {
			t.Errorf("unexpected call %q: the platform is up to date", c)
		}
	}
	for _, ns := range []string{"flux-system", "jazo-product"} {
		if _, p, _ := h.pullSecret(t, ns); p != "rotated-again" {
			t.Errorf("%s/jazo-registry not refreshed by an up-to-date upgrade", ns)
		}
	}
	out := h.out.String()
	for _, want := range []string{
		"plateforme déjà à jour",
		"[3/8] Variables du cluster (",
		"variables inchangées (plateforme à jour) : mise à jour des identifiants seulement",
		"Secret flux-system/jazo-registry (registre rg.fr-par.scw.cloud) : mis à jour",
		"[4/8] Amorçage de Flux : ignorée (déjà à jour)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "rotated-again") {
		t.Errorf("output leaks the password:\n%s", out)
	}
}
