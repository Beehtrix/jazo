// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/state"
)

// installed returns a harness whose cluster has been installed with v0.1.0
// (Flux applied v0.1.0@sha256:old), with the recorded calls and output reset
// and the binary now at v0.2.0.
func installed(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	h.rec.calls, h.kube.applied = nil, nil
	h.out.Reset()
	h.kube.rootRevision = "v0.1.0@sha256:old"
	h.inst.Version = "v0.2.0"
	return h
}

func TestUpgrade_pushesNewRevisionAndWaits(t *testing.T) {
	h := installed(t)
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	want := []string{
		"kube.New kubeconfig",
		"kube.Get Kustomization/flux-system/jazo-root",
		"kube.EnsureSecrets",
		"kube.NodeArchitecture",
		"operatorBinary arm64",
		"pushImage localhost:5111/jazo/operator:v0.2.0",
		"apiBinary arm64",
		"pushImage localhost:5111/jazo/api:v0.2.0",
		"push localhost:5111/jazo/platform-core:v0.2.0 v0.2.0",
		"kube.EnsureConfigMap flux-system/jazo-cluster-vars 127.0.0.1.sslip.io",
		"kube.EnsureConfigMap jazo-product/jazo-cluster-vars 127.0.0.1.sslip.io",
		"flux.Bootstrap oci://k3d-jazo-registry:5000/jazo/platform-core v0.2.0 ./clusters/local",
		"flux.WaitReady 20m0s v0.2.0@sha256:abc",
		"kube.ReadSecretKey cert-manager/jazo-local-ca tls.crt",
		"kube.Get Tenant/default",
		"kube.Get Tenant/default",
		"kube.Apply Tenant/default",
		"kube.Get Tenant/chat",
		"kube.Apply Tenant/chat",
		"kube.Get Secret/jazo-chat/openwebui-connections",
		"kube.Get Deployment/jazo-chat/open-webui",
		"litellm.New https://api.127.0.0.1.sslip.io:8443 sk-admin CA-PEM",
		"litellm.Health",
		"litellm.Models sk-admin",
	}
	if !reflect.DeepEqual(h.rec.calls, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(h.rec.calls, "\n"), strings.Join(want, "\n"))
	}
	if got := h.kube.configMaps["jazo-product/jazo-cluster-vars"]["JAZO_OPERATOR_IMAGE"]; got != "k3d-jazo-registry:5000/jazo/operator:v0.2.0" {
		t.Errorf("JAZO_OPERATOR_IMAGE = %q", got)
	}
	// The tenants are re-applied unchanged (idempotent); no ApiKey is touched.
	if got := h.kube.appliedKind("ApiKey"); len(got) != 0 {
		t.Errorf("ApiKeys applied (no key change expected): %v", got)
	}
	out := h.out.String()
	for _, s := range []string{
		"[2/8] Publication des artefacts v0.2.0",
		"[5/8] Réconciliation de la plateforme",
		"[6/8] Locataires default et chat (",
		"[7/8] Locataire par défaut et clé d'administration : ignorée (déjà à jour)",
		"[8/8] Vérification de la clé d'administration",
		"Révision : v0.1.0@sha256:old → v0.2.0@sha256:abc",
		"Mise à niveau terminée en ",
		"État : plateforme prête sur la révision v0.2.0@sha256:abc, clé d'administration valide",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "sk-admin") {
		t.Errorf("the key value is printed:\n%s", out)
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if saved.PlatformCoreVersion != "v0.2.0" || len(saved.Upgrades) != 1 {
		t.Fatalf("state = %+v", saved)
	}
	if r := saved.Upgrades[0]; r.From != "v0.1.0@sha256:old" || r.To != "v0.2.0@sha256:abc" {
		t.Errorf("record = %+v", r)
	}
}

// A cluster installed before J3b has no API: the upgrade pushes its image
// after the operator's, under the new tag, and the cluster variable follows.
// A second pass over the same binary gives the same digest (reproducible
// image), so an unchanged API does not move the artifact digest.
func TestUpgrade_pushesAPIImage(t *testing.T) {
	h := installed(t)
	first, _ := h.pushed["localhost:5111/jazo/api:v0.1.0"].Digest()
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	img, ok := h.pushed["localhost:5111/jazo/api:v0.2.0"]
	if !ok {
		t.Fatalf("API image not pushed by the upgrade: %v", h.rec.calls)
	}
	if d, _ := img.Digest(); d != first {
		t.Errorf("API digest %s after the upgrade, want the unchanged %s", d, first)
	}
	if got := h.meta.Annotations["ai.jazo.api.digest"]; got != first.String() {
		t.Errorf("artifact annotation ai.jazo.api.digest = %q, want %s", got, first)
	}
	if got := h.kube.configMaps["flux-system/jazo-cluster-vars"]["JAZO_API_IMAGE"]; got != "k3d-jazo-registry:5000/jazo/api:v0.2.0" {
		t.Errorf("JAZO_API_IMAGE = %q", got)
	}
}

func TestUpgrade_noChangeIsFast(t *testing.T) {
	h := installed(t)
	// Same content as the applied revision (a dev build gets another tag, same digest).
	h.inst.Version = "dev"
	h.kube.rootRevision = "v0.1.0@sha256:abc"
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	for _, c := range h.rec.calls {
		// The only kube.Ensure* call allowed is kube.EnsureSecrets (step 1,
		// before the publication, which creates only the missing Secrets).
		if strings.HasPrefix(c, "flux.Bootstrap") || (strings.HasPrefix(c, "kube.Ensure") && c != "kube.EnsureSecrets") {
			t.Errorf("unexpected call %q: the platform is up to date", c)
		}
	}
	// The wait still runs, on the revision Flux follows (the children may lag behind jazo-root).
	if !contains(h.rec.calls, "flux.WaitReady 20m0s v0.1.0@sha256:abc") {
		t.Errorf("reconciliation not checked: %v", h.rec.calls)
	}
	if !contains(h.rec.calls, "litellm.Models sk-admin") {
		t.Errorf("admin key not checked: %v", h.rec.calls)
	}
	out := h.out.String()
	for _, s := range []string{
		"plateforme déjà à jour (sha256:abc) : vérification de la réconciliation…",
		"[3/8] Variables du cluster : ignorée (déjà à jour)",
		"[4/8] Amorçage de Flux : ignorée (déjà à jour)",
		"[5/8] Réconciliation de la plateforme (",
		"Révision : v0.1.0@sha256:abc (inchangée)",
		"État : plateforme prête sur la révision v0.1.0@sha256:abc, clé d'administration valide",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if saved.PlatformCoreVersion != "v0.1.0" || len(saved.Upgrades) != 0 {
		t.Errorf("state changed by a no-op upgrade: %+v", saved)
	}
}

func TestUpgrade_recordsHistory(t *testing.T) {
	h := installed(t)
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade v0.2.0: %v\n%s", err, h.out)
	}
	h.kube.rootRevision = "v0.2.0@sha256:abc"
	h.inst.Version, h.artifactDigest = "v0.3.0", "sha256:def"
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade v0.3.0: %v\n%s", err, h.out)
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Upgrades) != 2 {
		t.Fatalf("Upgrades = %+v", saved.Upgrades)
	}
	first, second := saved.Upgrades[0], saved.Upgrades[1]
	if first.From != "v0.1.0@sha256:old" || first.To != "v0.2.0@sha256:abc" ||
		second.From != "v0.2.0@sha256:abc" || second.To != "v0.3.0@sha256:def" {
		t.Errorf("records = %+v", saved.Upgrades)
	}
	if !second.At.After(first.At) || first.Duration <= 0 || first.Duration%time.Second != 0 {
		t.Errorf("At/Duration = %+v", saved.Upgrades)
	}
	if saved.PlatformCoreVersion != "v0.3.0" || saved.Tenant != "default" || saved.InstallSeconds == 0 {
		t.Errorf("state = %+v, want the install fields kept", saved)
	}
}

func TestUpgrade_failsWhenAdminKeyRejected(t *testing.T) {
	h := installed(t)
	delete(h.llm.validKeys, "sk-admin")
	err := h.inst.Upgrade(context.Background())
	if err == nil || !strings.Contains(err.Error(), "étape 8/8") ||
		!strings.Contains(err.Error(), "la clé d'administration (admin.key) est refusée par LiteLLM : relancez `jazo install` pour la régénérer") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "kube.Apply ApiKey") || strings.HasPrefix(c, "kube.Delete") {
			t.Errorf("unexpected call %q: upgrade never changes the key", c)
		}
	}
	// The platform did move to the new revision: the state says so.
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if saved.PlatformCoreVersion != "v0.2.0" || len(saved.Upgrades) != 1 {
		t.Errorf("state = %+v", saved)
	}
}

func TestUpgrade_requiresInstalledCluster(t *testing.T) {
	h := newHarness(t)
	err := h.inst.Upgrade(context.Background())
	if err == nil || err.Error() != "aucun cluster jazo : lancez `jazo install`" {
		t.Fatalf("err = %v", err)
	}
	if len(h.rec.calls) != 0 {
		t.Errorf("calls without a cluster: %v", h.rec.calls)
	}
}

func TestUpgrade_reportsFailingStep(t *testing.T) {
	h := installed(t)
	h.inst.Deps.Flux = failingFlux{&fakeFlux{r: h.rec}}
	err := h.inst.Upgrade(context.Background())
	if err == nil || !strings.Contains(err.Error(), "étape 5/8 (Réconciliation de la plateforme) : boom") {
		t.Fatalf("err = %v", err)
	}
	saved, _ := state.Load("jazo")
	if saved.PlatformCoreVersion != "v0.1.0" || len(saved.Upgrades) != 0 {
		t.Errorf("state recorded a failed upgrade: %+v", saved)
	}
}

func TestUpgrade_unknownPreviousRevision(t *testing.T) {
	h := installed(t)
	h.kube.rootRevision = ""
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	if !strings.Contains(h.out.String(), "Révision : (inconnue) → v0.2.0@sha256:abc") {
		t.Errorf("output:\n%s", h.out)
	}
	if !contains(h.rec.calls, "flux.WaitReady 20m0s v0.2.0@sha256:abc") {
		t.Errorf("no reconciliation without a known revision: %v", h.rec.calls)
	}
}

func TestConfigFromState(t *testing.T) {
	cfg := &config.Config{Name: "jazo", Profile: config.ProfileLocal, Domain: "d.sslip.io", AllowInternet: false,
		Ports: config.Ports{HTTP: 9080, HTTPS: 9443}, Registry: config.Registry{Name: "reg", Port: 5222},
		PlatformCore: config.PlatformCore{Version: "v9", Dir: "/old"}}
	got := ConfigFromState(&state.Cluster{Name: "jazo", Config: cfg})
	want := *cfg
	want.PlatformCore = config.PlatformCore{} // upgrade delivers the binary's own platform-core
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("ConfigFromState = %+v, want %+v", got, want)
	}

	// A state written before the configuration was recorded: defaults of
	// the profile, with the recorded name, domain and HTTPS port.
	old := &state.Cluster{Name: "lab", Profile: "local", Domain: "x.sslip.io",
		Endpoints: map[string]string{"api": "https://api.x.sslip.io:9443"}, Kubeconfig: "k"}
	got = ConfigFromState(old)
	if got.Name != "lab" || got.Domain != "x.sslip.io" || got.Ports.HTTPS != 9443 || got.Registry.Port != 5111 || !got.AllowInternet {
		t.Errorf("ConfigFromState(old) = %+v", got)
	}
}

func TestUpgrade_rerunAfterTimeoutWaitsAndRecords(t *testing.T) {
	h := installed(t)
	h.inst.Deps.Flux = failingFlux{&fakeFlux{r: h.rec}}
	if err := h.inst.Upgrade(context.Background()); err == nil {
		t.Fatal("first upgrade succeeded despite the failed wait")
	}
	// jazo-root applied the new digest, its children were not Ready yet.
	h.kube.rootRevision = "v0.2.0@sha256:abc"
	h.inst.Deps.Flux = &fakeFlux{r: h.rec}
	h.rec.calls = nil
	h.out.Reset()
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("re-run: %v\n%s", err, h.out)
	}
	if !contains(h.rec.calls, "flux.WaitReady 20m0s v0.2.0@sha256:abc") {
		t.Errorf("re-run did not wait for the reconciliation: %v", h.rec.calls)
	}
	if contains(h.rec.calls, "flux.Bootstrap oci://k3d-jazo-registry:5000/jazo/platform-core v0.2.0 ./clusters/local") {
		t.Errorf("bootstrap re-applied: %v", h.rec.calls)
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if saved.PlatformCoreVersion != "v0.2.0" || len(saved.Upgrades) != 1 {
		t.Fatalf("state = %+v", saved)
	}
	if r := saved.Upgrades[0]; r.From != "v0.1.0" || r.To != "v0.2.0@sha256:abc" {
		t.Errorf("record = %+v, want from the recorded version", r)
	}
	if !strings.Contains(h.out.String(), "Révision : v0.1.0 → v0.2.0@sha256:abc") {
		t.Errorf("output:\n%s", h.out)
	}

	// A third run finds the revision recorded: no second entry.
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("third run: %v", err)
	}
	if saved, _ := state.Load("jazo"); len(saved.Upgrades) != 1 {
		t.Errorf("Upgrades = %+v, want one entry", saved.Upgrades)
	}
}

// oldState rewrites the state as written before the configuration was recorded.
func oldState(t *testing.T) {
	t.Helper()
	st, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	st.Config = nil
	if err := state.Save(st); err != nil {
		t.Fatal(err)
	}
}

func TestUpgrade_oldStateReadsConfigFromCluster(t *testing.T) {
	h := installed(t)
	oldState(t)
	vars := h.kube.configMaps["flux-system/jazo-cluster-vars"]
	vars["JAZO_ALLOW_INTERNET"], vars["JAZO_HTTPS_PORT"], vars["JAZO_DOMAIN"] = "false", "9443", "lab.sslip.io"
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	if !strings.Contains(h.out.String(), "⚠ état local antérieur à la mise à niveau : configuration relue depuis le cluster") {
		t.Errorf("no warning:\n%s", h.out)
	}
	got := h.kube.configMaps["jazo-product/jazo-cluster-vars"]
	if got["JAZO_ALLOW_INTERNET"] != "false" || got["JAZO_HTTPS_PORT"] != "9443" || got["JAZO_DOMAIN"] != "lab.sslip.io" {
		t.Errorf("cluster vars reset: %v", got)
	}
	if o := got["JAZO_CONSOLE_ORIGIN"]; o != "https://console.lab.sslip.io:9443" {
		t.Errorf("JAZO_CONSOLE_ORIGIN = %q, want the origin derived from the variables read back", o)
	}
	saved, _ := state.Load("jazo")
	if saved.Config == nil || saved.Config.AllowInternet || saved.Config.Ports.HTTPS != 9443 {
		t.Errorf("Config not recorded from the cluster: %+v", saved.Config)
	}
}

// A cluster installed before JAZO_CONSOLE_ORIGIN existed gets it in both
// copies of jazo-cluster-vars before Flux is bootstrapped on the revision
// whose manifests name it.
func TestUpgrade_addsConsoleOriginBeforeBootstrap(t *testing.T) {
	h := installed(t)
	for _, ns := range []string{"flux-system", "jazo-product"} {
		delete(h.kube.configMaps[ns+"/jazo-cluster-vars"], "JAZO_CONSOLE_ORIGIN")
	}
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	want := h.inst.Cfg.BaseURL("console")
	for _, ns := range []string{"flux-system", "jazo-product"} {
		if got := h.kube.configMaps[ns+"/jazo-cluster-vars"]["JAZO_CONSOLE_ORIGIN"]; got != want {
			t.Errorf("%s/jazo-cluster-vars JAZO_CONSOLE_ORIGIN = %q, want %q", ns, got, want)
		}
	}
	vars, boot := -1, -1
	for i, c := range h.rec.calls {
		if strings.HasPrefix(c, "kube.EnsureConfigMap flux-system/jazo-cluster-vars") && vars < 0 {
			vars = i
		}
		if strings.HasPrefix(c, "flux.Bootstrap") && boot < 0 {
			boot = i
		}
	}
	if vars < 0 || boot < 0 || vars > boot {
		t.Errorf("variables written at %d, bootstrap at %d: want the variables first (%v)", vars, boot, h.rec.calls)
	}
}

func TestUpgrade_oldStateWithoutClusterVarsAborts(t *testing.T) {
	h := installed(t)
	oldState(t)
	delete(h.kube.configMaps, "flux-system/jazo-cluster-vars")
	err := h.inst.Upgrade(context.Background())
	if err == nil || !strings.Contains(err.Error(), "configuration du cluster illisible (ConfigMap flux-system/jazo-cluster-vars)") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "push") || strings.HasPrefix(c, "kube.Ensure") {
			t.Errorf("unexpected call %q after the unreadable configuration", c)
		}
	}
}

// A CI build re-pushes the same tag (its commit hash) with new content: the
// wait must target the new digest, and the bootstrap must ask Flux to
// re-resolve the tag at once.
func TestUpgrade_sameTagNewContentWaitsForTheNewDigest(t *testing.T) {
	h := installed(t)
	h.inst.Version = "v0.1.0"
	h.kube.rootRevision = "v0.1.0@sha256:abc"
	h.artifactDigest = "sha256:new"
	ff := h.inst.Deps.Flux.(*fakeFlux)
	ff.sources = nil
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	if !contains(h.rec.calls, "flux.WaitReady 20m0s v0.1.0@sha256:new") {
		t.Errorf("wait not on the new digest: %v", h.rec.calls)
	}
	if len(ff.sources) != 1 || ff.sources[0].RequestedAt == "" {
		t.Errorf("bootstrap without a reconcile request: %+v", ff.sources)
	}
	if !strings.Contains(h.out.String(), "Révision : v0.1.0@sha256:abc → v0.1.0@sha256:new") {
		t.Errorf("output:\n%s", h.out)
	}
}

// j1Cluster turns an installed harness into a J1 cluster: no Tenant field in
// the state, no Tenant or ApiKey in the cluster, a valid admin.key whose key
// no ApiKey manages.
func j1Cluster(t *testing.T, h *harness) {
	t.Helper()
	st, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	st.Tenant = ""
	if err := state.Save(st); err != nil {
		t.Fatal(err)
	}
	h.kube.tenantModels, h.kube.apiKeyExists, h.kube.adminSecret = nil, false, ""
}

func TestUpgrade_runsDefaultTenantStepOnJ1Cluster(t *testing.T) {
	h := installed(t)
	j1Cluster(t, h)
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	out := h.out.String()
	for _, want := range []string{
		"[6/8] Locataires default et chat : ignorée (créés à l'étape suivante)",
		"[7/8] Locataire par défaut et clé d'administration (",
		"clé J1 remplacée par la clé gérée default-admin",
		"[8/8] Vérification de la clé d'administration",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	var seq []string
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "flux.WaitReady") || strings.HasPrefix(c, "kube.Apply Tenant") ||
			strings.HasPrefix(c, "kube.Apply ApiKey") || strings.HasPrefix(c, "litellm.Models") {
			seq = append(seq, c)
		}
	}
	want := []string{
		"flux.WaitReady 20m0s v0.2.0@sha256:abc",
		"kube.Apply Tenant/default",
		"kube.Apply Tenant/chat",
		"kube.Apply ApiKey/tenant-default/default-admin",
		"litellm.Models sk-admin-2",
		"litellm.Models sk-admin-2",
	}
	if !reflect.DeepEqual(seq, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(seq, "\n"), strings.Join(want, "\n"))
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Tenant != "default" {
		t.Errorf("state Tenant = %q, want default", saved.Tenant)
	}
}

func TestUpgrade_runsDefaultTenantStepWhenTenantMissing(t *testing.T) {
	h := installed(t)
	// The state records the tenant, but the cluster lost it.
	h.kube.tenantModels = nil
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	if !contains(h.rec.calls, "kube.Apply Tenant/default") {
		t.Errorf("Tenant not applied: %v", h.rec.calls)
	}
	if strings.Contains(h.out.String(), "Locataire par défaut et clé d'administration : ignorée") {
		t.Errorf("step 5 skipped:\n%s", h.out)
	}
}

// j2bCluster makes the installed cluster look like a J2b/J2c one: a default
// Tenant without the models shared since (embed-default) and with a model the
// administrator added, no Tenant chat, and no jazo.ai/shared-models-offered
// annotation (it did not exist).
func j2bCluster(h *harness) {
	h.kube.tenantModels = []string{"chat-default", "mistral-7b"}
	h.kube.chatTenantModels = nil
	h.kube.offered = nil
}

func TestUpgrade_createsChatTenantOnJ2bCluster(t *testing.T) {
	h := installed(t)
	j2bCluster(h)
	// The new revision shares the embedding model of the chat RAG.
	src := h.inst.Source.(fstest.MapFS)
	src["platform-core/models/local/embed.yaml"] = &fstest.MapFile{Data: []byte(
		"apiVersion: jazo.ai/v1alpha1\nkind: ModelDeployment\nmetadata: {name: embed-default, namespace: jazo-models}\nspec: {model: bge-m3, aliases: [embed-default]}\n")}
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	tenants := h.kube.appliedKind("Tenant")
	if len(tenants) != 2 || nested(tenants[0], "metadata", "name") != "default" || nested(tenants[1], "metadata", "name") != "chat" {
		t.Fatalf("applied Tenants = %v, want default then chat", tenants)
	}
	want := []any{"bge-m3", "chat-default", "embed-default", "mistral-7b", "qwen2.5-0.5b-instruct"}
	if got := nested(tenants[0], "spec", "allowedModels"); !reflect.DeepEqual(got, want) {
		t.Errorf("default allowedModels = %v, want the union %v (nothing removed)", got, want)
	}
	ct := tenants[1]
	if nested(ct, "spec", "chat", "enabled") != true {
		t.Errorf("chat Tenant = %v, want spec.chat.enabled", ct)
	}
	if got, want := nested(ct, "spec", "allowedModels"), []any{"bge-m3", "chat-default", "embed-default", "qwen2.5-0.5b-instruct"}; !reflect.DeepEqual(got, want) {
		t.Errorf("chat allowedModels = %v, want the shared models %v", got, want)
	}
	if got := h.kube.appliedKind("ApiKey"); len(got) != 0 {
		t.Errorf("ApiKeys applied: %v", got)
	}
	if !strings.Contains(h.out.String(), "[6/8] Locataires default et chat (") {
		t.Errorf("output:\n%s", h.out)
	}
}

func TestUpgrade_upToDateClusterKeepsTenants(t *testing.T) {
	h := installed(t)
	h.inst.Version = "dev"
	h.kube.rootRevision = "v0.1.0@sha256:abc"
	// Models added by the administrator to both tenants since the install.
	h.kube.tenantModels = []string{"chat-default", "mistral-7b", "qwen2.5-0.5b-instruct"}
	h.kube.chatTenantModels = []string{"chat-default", "llama-3", "qwen2.5-0.5b-instruct"}
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	tenants := h.kube.appliedKind("Tenant")
	if len(tenants) != 2 {
		t.Fatalf("applied Tenants = %v", tenants)
	}
	if got, want := nested(tenants[0], "spec", "allowedModels"), []any{"chat-default", "mistral-7b", "qwen2.5-0.5b-instruct"}; !reflect.DeepEqual(got, want) {
		t.Errorf("default allowedModels = %v, want unchanged %v", got, want)
	}
	if got, want := nested(tenants[1], "spec", "allowedModels"), []any{"chat-default", "llama-3", "qwen2.5-0.5b-instruct"}; !reflect.DeepEqual(got, want) {
		t.Errorf("chat allowedModels = %v, want unchanged %v", got, want)
	}
	if got := h.kube.appliedKind("ApiKey"); len(got) != 0 {
		t.Errorf("ApiKeys applied: %v", got)
	}
}

// Review Focus 2 (J3a): the Secrets a new revision needs (e.g. the
// litellm-audit Secret the LiteLLM pod reads) exist before the artifact is
// published, so that Flux never applies a revision whose Secrets are missing,
// even when the tag Flux follows is re-pushed with new content.
func TestUpgrade_createsSecretsBeforePublishing(t *testing.T) {
	for _, tc := range []struct {
		name, version, root, digest string
	}{
		{"new version", "v0.2.0", "v0.1.0@sha256:old", ""},
		{"same tag, new content", "v0.1.0", "v0.1.0@sha256:abc", "sha256:new"},
		{"up to date", "dev", "v0.1.0@sha256:abc", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := installed(t)
			h.inst.Version, h.kube.rootRevision = tc.version, tc.root
			if tc.digest != "" {
				h.artifactDigest = tc.digest
			}
			if err := h.inst.Upgrade(context.Background()); err != nil {
				t.Fatalf("Upgrade: %v\n%s", err, h.out)
			}
			secretsAt, publishAt := -1, -1
			for i, c := range h.rec.calls {
				if c == "kube.EnsureSecrets" && secretsAt < 0 {
					secretsAt = i
				}
				if (strings.HasPrefix(c, "pushImage ") || strings.HasPrefix(c, "push ")) && publishAt < 0 {
					publishAt = i
				}
			}
			if secretsAt < 0 || publishAt < 0 || secretsAt > publishAt {
				t.Errorf("kube.EnsureSecrets at %d, first push at %d: the Secrets must be created before the publication\n%s",
					secretsAt, publishAt, strings.Join(h.rec.calls, "\n"))
			}
			if !strings.Contains(h.out.String(), "[1/8] Secrets du cluster") {
				t.Errorf("output lacks the first step « Secrets du cluster »:\n%s", h.out)
			}
		})
	}
}

// sharedEmbed adds the embedding model of the chat RAG to the shared models
// of the revision the harness upgrades to.
func sharedEmbed(h *harness) {
	src := h.inst.Source.(fstest.MapFS)
	src["platform-core/models/local/embed.yaml"] = &fstest.MapFile{Data: []byte(
		"apiVersion: jazo.ai/v1alpha1\nkind: ModelDeployment\nmetadata: {name: embed-default, namespace: jazo-models}\nspec: {model: bge-m3, aliases: [embed-default]}\n")}
}

func allowedOf(t *testing.T, tn map[string]any) []any {
	t.Helper()
	got, _ := nested(tn, "spec", "allowedModels").([]any)
	return got
}

// A shared model an administrator removed from a tenant by hand is not
// offered again by the next upgrade (J2d carry-over): the installer records
// the shared models it already offered in jazo.ai/shared-models-offered.
func TestUpgrade_removedSharedModelIsNotImposedAgain(t *testing.T) {
	h := installed(t)
	if got := h.kube.offered["default"]; got != "chat-default,qwen2.5-0.5b-instruct" {
		t.Fatalf("after the install, annotation of default = %q, want the shared models", got)
	}
	// An administrator removes the model from both tenants.
	h.kube.tenantModels = []string{"chat-default", "mistral-7b"}
	h.kube.chatTenantModels = []string{"chat-default"}
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	tenants := h.kube.appliedKind("Tenant")
	if len(tenants) != 2 {
		t.Fatalf("applied Tenants = %v", tenants)
	}
	if got, want := allowedOf(t, tenants[0]), []any{"chat-default", "mistral-7b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("default allowedModels = %v, want %v (the removed shared model stays removed)", got, want)
	}
	if got, want := allowedOf(t, tenants[1]), []any{"chat-default"}; !reflect.DeepEqual(got, want) {
		t.Errorf("chat allowedModels = %v, want %v", got, want)
	}
}

// A shared model that is new in the revision is offered once, then recorded:
// removed by hand afterwards it does not come back either.
func TestUpgrade_newSharedModelIsOfferedOnce(t *testing.T) {
	h := installed(t)
	sharedEmbed(h)
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	tenants := h.kube.appliedKind("Tenant")
	if len(tenants) != 2 {
		t.Fatalf("applied Tenants = %v", tenants)
	}
	want := []any{"bge-m3", "chat-default", "embed-default", "qwen2.5-0.5b-instruct"}
	for i, name := range []string{"default", "chat"} {
		if got := allowedOf(t, tenants[i]); !reflect.DeepEqual(got, want) {
			t.Errorf("%s allowedModels = %v, want the new shared models added: %v", name, got, want)
		}
		if got, wantA := h.kube.offered[name], "bge-m3,chat-default,embed-default,qwen2.5-0.5b-instruct"; got != wantA {
			t.Errorf("%s annotation = %q, want %q", name, got, wantA)
		}
	}
	// Removed by hand, then a second upgrade of the same revision.
	h.kube.tenantModels = []string{"chat-default", "embed-default", "qwen2.5-0.5b-instruct"}
	h.kube.chatTenantModels = []string{"chat-default", "embed-default", "qwen2.5-0.5b-instruct"}
	h.kube.applied = nil
	h.inst.Version = "v0.3.0"
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("second Upgrade: %v\n%s", err, h.out)
	}
	tenants = h.kube.appliedKind("Tenant")
	if len(tenants) != 2 {
		t.Fatalf("applied Tenants = %v", tenants)
	}
	for i, name := range []string{"default", "chat"} {
		if got := allowedOf(t, tenants[i]); contains(toStrings(got), "bge-m3") {
			t.Errorf("%s allowedModels = %v: bge-m3 removed by hand came back", name, got)
		}
	}
}

func toStrings(xs []any) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i], _ = x.(string)
	}
	return out
}

// A cluster installed before the annotation existed has no record of what was
// offered: the shared models are offered once, and recorded.
func TestUpgrade_clusterWithoutAnnotationIsOfferedOnceAndRecorded(t *testing.T) {
	h := installed(t)
	j2bCluster(h)
	h.kube.offered = nil
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	tenants := h.kube.appliedKind("Tenant")
	if len(tenants) != 2 {
		t.Fatalf("applied Tenants = %v", tenants)
	}
	if got, want := allowedOf(t, tenants[0]), []any{"chat-default", "mistral-7b", "qwen2.5-0.5b-instruct"}; !reflect.DeepEqual(got, want) {
		t.Errorf("default allowedModels = %v, want %v", got, want)
	}
	for _, name := range []string{"default", "chat"} {
		if got := h.kube.offered[name]; got != "chat-default,qwen2.5-0.5b-instruct" {
			t.Errorf("%s annotation = %q, want the shared models", name, got)
		}
	}
}

// Review Focus 5: a write made by someone else between the read and the
// apply is not overwritten. The apply carries the resourceVersion read, the
// API server refuses it, and the installer reads again and applies the union.
func TestUpgrade_concurrentTenantWriteIsKept(t *testing.T) {
	h := installed(t)
	sharedEmbed(h)
	done := false
	h.kube.beforeTenantApply = func(name string) {
		if name == "default" && !done {
			done = true
			h.kube.tenantModels = append(h.kube.tenantModels, "added-meanwhile")
			h.kube.rv++
		}
	}
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	var def map[string]any
	for _, tn := range h.kube.appliedKind("Tenant") {
		if nested(tn, "metadata", "name") == "default" {
			def = tn
		}
	}
	if def == nil {
		t.Fatal("default Tenant never applied")
	}
	if got := allowedOf(t, def); !contains(toStrings(got), "added-meanwhile") || !contains(toStrings(got), "bge-m3") {
		t.Errorf("default allowedModels = %v: want the concurrent write kept and the new shared model added", got)
	}
	if h.kube.tenantApplies < 3 { // default refused, default accepted, chat
		t.Errorf("Tenant applies = %d, want a retry after the conflict", h.kube.tenantApplies)
	}
}

// Five attempts at most: a Tenant that changes at every attempt fails the
// step with a message, it does not loop.
func TestUpgrade_tenantWriteGivesUpAfterFiveConflicts(t *testing.T) {
	h := installed(t)
	h.kube.beforeTenantApply = func(string) { h.kube.rv++ }
	h.kube.tenantApplies = 0
	err := h.inst.Upgrade(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Tenant default") || !strings.Contains(err.Error(), "5") {
		t.Fatalf("Upgrade error = %v, want a refusal naming Tenant default and the 5 attempts", err)
	}
	if h.kube.tenantApplies != 5 {
		t.Errorf("Tenant applies = %d, want 5", h.kube.tenantApplies)
	}
}
