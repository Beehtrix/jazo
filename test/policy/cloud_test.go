// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"testing"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"sigs.k8s.io/yaml"

	platform "jazo.ai/platform"
)

const (
	configsDir = "platform-core/infrastructure/configs/"
	// cloudPathPrefix is the infra-configs path of the cloud profile without
	// its TLS mode suffix (${JAZO_TLS_MODE}).
	cloudPathPrefix = "./infrastructure/configs/cloud-"
	cloudBase       = configsDir + "cloud-base/"
	cloudHTTP01     = configsDir + "cloud-http01/"
	cloudDNS01      = configsDir + "cloud-dns01/"
)

// tlsModes are the values of JAZO_TLS_MODE: each one is a directory
// infrastructure/configs/cloud-<mode>.
var tlsModes = []string{"http01", "dns01"}

// cloudHosts are the only hosts of a cloud cluster (Let's Encrypt: never more
// than three certificates per cluster).
var cloudHosts = []string{"api", "auth", "chat", "console", "grafana"}

var acmeServers = map[string]string{
	"letsencrypt-staging": "https://acme-staging-v02.api.letsencrypt.org/directory",
	"letsencrypt-prod":    "https://acme-v02.api.letsencrypt.org/directory",
}

// docsOf returns the documents of kind under the directory prefix dir.
func docsOf(t *testing.T, dir, kind string) []manifestDoc {
	t.Helper()
	var out []manifestDoc
	for _, d := range loadDocs(t) {
		if strings.HasPrefix(d.file, dir) && d.obj["kind"] == kind {
			out = append(out, d)
		}
	}
	return out
}

func str(obj map[string]any, keys ...string) string {
	v, _ := lookup(obj, keys...)
	s, _ := v.(string)
	return s
}

func list(obj map[string]any, keys ...string) []map[string]any {
	v, _ := lookup(obj, keys...)
	l, _ := v.([]any)
	out := make([]map[string]any, 0, len(l))
	for _, e := range l {
		m, _ := e.(map[string]any)
		out = append(out, m)
	}
	return out
}

func strs(obj map[string]any, keys ...string) []string {
	v, _ := lookup(obj, keys...)
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, e := range l {
		s, _ := e.(string)
		out = append(out, s)
	}
	return out
}

// applyJSONPatch applies the JSON 6902 patch ops (YAML, as written in a
// kustomization or a Flux Kustomization) to obj.
func applyJSONPatch(t *testing.T, obj map[string]any, ops string) map[string]any {
	t.Helper()
	opsJSON, err := yaml.YAMLToJSON([]byte(ops))
	if err != nil {
		t.Fatalf("JSON patch: %v", err)
	}
	p, err := jsonpatch.DecodePatch(opsJSON)
	if err != nil {
		t.Fatalf("JSON patch %q: %v", ops, err)
	}
	doc, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	patched, err := p.Apply(doc)
	if err != nil {
		t.Fatalf("JSON patch %q: %v", ops, err)
	}
	var out map[string]any
	if err := json.Unmarshal(patched, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// renderKustomization renders the kustomization directory dir (embedded path,
// trailing slash) as kustomize would for what this tree uses: file and
// directory resources, then inline JSON 6902 patches targeting kind and name.
func renderKustomization(t *testing.T, dir string) []map[string]any {
	t.Helper()
	var k map[string]any
	if err := yaml.Unmarshal(readEmbedded(t, dir+"kustomization.yaml"), &k); err != nil {
		t.Fatalf("%skustomization.yaml: %v", dir, err)
	}
	byFile := map[string][]map[string]any{}
	for _, d := range loadDocs(t) {
		byFile[d.file] = append(byFile[d.file], d.obj)
	}
	var out []map[string]any
	listed := map[string]bool{}
	for _, r := range strs(k, "resources") {
		p := path.Clean(dir + r)
		listed[p] = true
		if _, err := fs.Stat(platform.PlatformCore, p+"/kustomization.yaml"); err == nil {
			out = append(out, renderKustomization(t, p+"/")...)
			continue
		}
		docs, ok := byFile[p]
		if !ok {
			t.Fatalf("%skustomization.yaml: resource %s not found", dir, r)
		}
		out = append(out, docs...)
	}
	// A manifest of the directory that kustomize does not list is never applied.
	entries, err := fs.ReadDir(platform.PlatformCore, strings.TrimSuffix(dir, "/"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if p := dir + e.Name(); !e.IsDir() && e.Name() != "kustomization.yaml" && path.Ext(p) == ".yaml" && !listed[p] {
			t.Errorf("%skustomization.yaml does not list %s", dir, e.Name())
		}
	}
	for _, p := range list(k, "patches") {
		kind, name := str(p, "target", "kind"), str(p, "target", "name")
		if kind == "" || name == "" || str(p, "patch") == "" {
			t.Fatalf("%skustomization.yaml: only inline patches with target kind and name are supported: %v", dir, p)
		}
		matched := 0
		for i, obj := range out {
			if obj["kind"] == kind && str(obj, "metadata", "name") == name {
				out[i] = applyJSONPatch(t, obj, str(p, "patch"))
				matched++
			}
		}
		if matched != 1 {
			t.Errorf("%skustomization.yaml: patch on %s/%s matches %d objects, want 1", dir, kind, name, matched)
		}
	}
	return out
}

// cloudObjects returns the rendered objects of kind of infra-configs in the
// TLS mode mode.
func cloudObjects(t *testing.T, mode, kind string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, obj := range renderKustomization(t, configsDir+"cloud-"+mode+"/") {
		if obj["kind"] == kind {
			out = append(out, obj)
		}
	}
	return out
}

// covers reports whether a certificate for dnsNames is valid for host.
func covers(dnsNames []string, host string) bool {
	if slices.Contains(dnsNames, host) {
		return true
	}
	_, parent, ok := strings.Cut(host, ".")
	return ok && slices.Contains(dnsNames, "*."+parent)
}

func TestCloudTLSModesRenderBaseAndOverlay(t *testing.T) {
	for _, mode := range tlsModes {
		var k map[string]any
		if err := yaml.Unmarshal(readEmbedded(t, configsDir+"cloud-"+mode+"/kustomization.yaml"), &k); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(strs(k, "resources"), "../cloud-base") {
			t.Errorf("cloud-%s does not build on ../cloud-base", mode)
		}
		if n := len(cloudObjects(t, mode, "EnvoyProxy")); n != 1 {
			t.Errorf("cloud-%s: %d EnvoyProxy, want 1 (from cloud-base)", mode, n)
		}
	}
	for _, kind := range []string{"ClusterIssuer", "Certificate", "HelmRelease"} {
		if n := len(docsOf(t, cloudBase, kind)); n != 0 {
			t.Errorf("cloud-base declares %d %s: issuers, certificates and solvers belong to a TLS mode", n, kind)
		}
	}
}

func TestCloudGatewayHasOneHTTPSListenerPerHost(t *testing.T) {
	for _, mode := range tlsModes {
		testCloudGateway(t, mode)
	}
}

func testCloudGateway(t *testing.T, mode string) {
	gws := cloudObjects(t, mode, "Gateway")
	if len(gws) != 1 || str(gws[0], "metadata", "name") != "jazo" || str(gws[0], "metadata", "namespace") != "jazo-gateway" {
		t.Fatalf("cloud-%s: want exactly Gateway jazo-gateway/jazo, got %d", mode, len(gws))
	}
	gw := gws[0]
	if _, annotated := lookup(gw, "metadata", "annotations", "cert-manager.io/cluster-issuer"); annotated {
		t.Errorf("cloud-%s: Gateway must not use the cert-manager Gateway shim: its Certificates are explicit", mode)
	}
	certs := map[string][]string{}
	for _, c := range cloudObjects(t, mode, "Certificate") {
		certs[str(c, "spec", "secretName")] = strs(c, "spec", "dnsNames")
	}
	var https []string
	http := 0
	for _, l := range list(gw, "spec", "listeners") {
		name := str(l, "name")
		switch str(l, "protocol") {
		case "HTTP":
			http++
			if fmt.Sprint(l["port"]) != "80" {
				t.Errorf("cloud-%s: HTTP listener %s: port %v, want 80 (ACME HTTP-01, redirect)", mode, name, l["port"])
			}
		case "HTTPS":
			https = append(https, name)
			host := name + ".${JAZO_DOMAIN}"
			if str(l, "hostname") != host {
				t.Errorf("cloud-%s: listener %s: hostname %q, want %q", mode, name, str(l, "hostname"), host)
			}
			refs := list(l, "tls", "certificateRefs")
			if len(refs) != 1 {
				t.Errorf("cloud-%s: listener %s: %d certificateRefs, want 1", mode, name, len(refs))
				continue
			}
			dns, ok := certs[str(refs[0], "name")]
			if !ok || !covers(dns, host) {
				t.Errorf("cloud-%s: listener %s: Secret %q is not the secretName of a Certificate for its host", mode, name, str(refs[0], "name"))
			}
		default:
			t.Errorf("cloud-%s: listener %s: unexpected protocol %q", mode, name, str(l, "protocol"))
		}
	}
	sort.Strings(https)
	if !slices.Equal(https, cloudHosts) {
		t.Errorf("cloud-%s: HTTPS listeners %v, want %v", mode, https, cloudHosts)
	}
	if http != 1 {
		t.Errorf("cloud-%s: %d HTTP listeners, want 1", mode, http)
	}
	if str(gw, "spec", "infrastructure", "parametersRef", "kind") != "EnvoyProxy" {
		t.Errorf("cloud-%s: Gateway does not reference its EnvoyProxy (spec.infrastructure.parametersRef)", mode)
	}
}

// checkIssuerRef checks that Certificate c uses the ClusterIssuer chosen by
// JAZO_TLS_ISSUER and lives in the Gateway namespace.
func checkIssuerRef(t *testing.T, mode string, c map[string]any) {
	t.Helper()
	name := str(c, "metadata", "name")
	if str(c, "metadata", "namespace") != "jazo-gateway" {
		t.Errorf("cloud-%s: Certificate %s: not in the Gateway namespace jazo-gateway", mode, name)
	}
	if got := str(c, "spec", "issuerRef", "name"); got != "${JAZO_TLS_ISSUER}" {
		t.Errorf("cloud-%s: Certificate %s: issuerRef.name %q, want ${JAZO_TLS_ISSUER}", mode, name, got)
	}
	if got := str(c, "spec", "issuerRef", "kind"); got != "ClusterIssuer" {
		t.Errorf("cloud-%s: Certificate %s: issuerRef.kind %q, want ClusterIssuer", mode, name, got)
	}
}

// checkIssuers checks the two Let's Encrypt ClusterIssuers of mode and
// returns their single solver by name.
func checkIssuers(t *testing.T, mode string) map[string]map[string]any {
	t.Helper()
	got := cloudObjects(t, mode, "ClusterIssuer")
	if len(got) != len(acmeServers) {
		t.Errorf("cloud-%s: %d ClusterIssuers, want %d", mode, len(got), len(acmeServers))
	}
	solvers := map[string]map[string]any{}
	for _, obj := range got {
		name := str(obj, "metadata", "name")
		if server, ok := acmeServers[name]; !ok || str(obj, "spec", "acme", "server") != server {
			t.Errorf("cloud-%s: ClusterIssuer %s: unexpected or wrong ACME server %q", mode, name, str(obj, "spec", "acme", "server"))
		}
		if str(obj, "spec", "acme", "email") != "${JAZO_ACME_EMAIL}" {
			t.Errorf("cloud-%s: ClusterIssuer %s: email is not ${JAZO_ACME_EMAIL}", mode, name)
		}
		s := list(obj, "spec", "acme", "solvers")
		if len(s) != 1 {
			t.Errorf("cloud-%s: ClusterIssuer %s: %d solvers, want 1", mode, name, len(s))
			continue
		}
		solvers[name] = s[0]
	}
	return solvers
}

func TestCloudCertificatesUseIssuerVariable(t *testing.T) {
	certs := cloudObjects(t, "http01", "Certificate")
	if len(certs) != len(cloudHosts) {
		t.Fatalf("cloud-http01: %d Certificates, want %d (one per host)", len(certs), len(cloudHosts))
	}
	for _, c := range certs {
		checkIssuerRef(t, "http01", c)
	}
	for name, s := range checkIssuers(t, "http01") {
		refs := list(s, "http01", "gatewayHTTPRoute", "parentRefs")
		if len(refs) != 1 || str(refs[0], "name") != "jazo" || str(refs[0], "namespace") != "jazo-gateway" ||
			str(refs[0], "kind") != "Gateway" || str(refs[0], "sectionName") != "http" {
			t.Errorf("cloud-http01: ClusterIssuer %s: HTTP-01 solver does not target listener http of Gateway jazo-gateway/jazo: %v", name, refs)
		}
	}
	if n := len(cloudObjects(t, "http01", "HelmRelease")); n != 0 {
		t.Errorf("cloud-http01 installs %d HelmReleases, want none (the DNS-01 webhook belongs to cloud-dns01)", n)
	}
}

func TestCloudDNS01UsesWildcardCertificate(t *testing.T) {
	certs := cloudObjects(t, "dns01", "Certificate")
	if len(certs) != 1 {
		t.Fatalf("cloud-dns01: %d Certificates, want 1 (wildcard)", len(certs))
	}
	c := certs[0]
	if str(c, "metadata", "name") != "jazo-wildcard" || str(c, "spec", "secretName") != "jazo-wildcard-tls" {
		t.Errorf("cloud-dns01: Certificate %s/Secret %s, want jazo-wildcard/jazo-wildcard-tls", str(c, "metadata", "name"), str(c, "spec", "secretName"))
	}
	dns := strs(c, "spec", "dnsNames")
	sort.Strings(dns)
	if want := []string{"${JAZO_DOMAIN}", "*.${JAZO_DOMAIN}"}; !slices.Equal(dns, want) {
		t.Errorf("cloud-dns01: dnsNames %v, want %v", dns, want)
	}
	checkIssuerRef(t, "dns01", c)
	gws := cloudObjects(t, "dns01", "Gateway")
	if len(gws) != 1 {
		t.Fatalf("cloud-dns01: %d Gateways, want 1", len(gws))
	}
	n := 0
	for _, l := range list(gws[0], "spec", "listeners") {
		if str(l, "protocol") != "HTTPS" {
			continue
		}
		n++
		refs := list(l, "tls", "certificateRefs")
		if len(refs) != 1 || str(refs[0], "name") != "jazo-wildcard-tls" {
			t.Errorf("cloud-dns01: listener %s does not reference only Secret jazo-wildcard-tls: %v", str(l, "name"), refs)
		}
	}
	if n != len(cloudHosts) {
		t.Errorf("cloud-dns01: %d HTTPS listeners, want %d", n, len(cloudHosts))
	}
}

// scalewayDNSKeys are the keys of the Secret cert-manager/scaleway-dns
// (created by `jazo install` from the lab application key) read by the
// webhook solver: config field -> key.
var scalewayDNSKeys = map[string]string{
	"accessKeySecretRef": "SCW_ACCESS_KEY",
	"secretKeySecretRef": "SCW_SECRET_KEY",
}

func TestCloudDNS01IssuerUsesScalewayWebhook(t *testing.T) {
	for name, s := range checkIssuers(t, "dns01") {
		if _, ok := s["http01"]; ok {
			t.Errorf("cloud-dns01: ClusterIssuer %s has an HTTP-01 solver", name)
		}
		if g := str(s, "dns01", "webhook", "groupName"); g != "acme.scaleway.com" {
			t.Errorf("cloud-dns01: ClusterIssuer %s: webhook groupName %q, want acme.scaleway.com", name, g)
		}
		if n := str(s, "dns01", "webhook", "solverName"); n != "scaleway" {
			t.Errorf("cloud-dns01: ClusterIssuer %s: webhook solverName %q, want scaleway", name, n)
		}
		for ref, key := range scalewayDNSKeys {
			if str(s, "dns01", "webhook", "config", ref, "name") != "scaleway-dns" || str(s, "dns01", "webhook", "config", ref, "key") != key {
				t.Errorf("cloud-dns01: ClusterIssuer %s: config.%s is not Secret scaleway-dns key %s", name, ref, key)
			}
		}
	}

	hrs := cloudObjects(t, "dns01", "HelmRelease")
	if len(hrs) != 1 {
		t.Fatalf("cloud-dns01: %d HelmReleases, want 1 (scaleway-certmanager-webhook)", len(hrs))
	}
	hr := hrs[0]
	for _, c := range []struct{ got, want string }{
		{str(hr, "metadata", "name"), "scaleway-certmanager-webhook"},
		{str(hr, "metadata", "namespace"), "cert-manager"},
		{str(hr, "spec", "chart", "spec", "chart"), "scaleway-certmanager-webhook"},
		{str(hr, "spec", "chart", "spec", "version"), scalewayWebhookChart},
		{str(hr, "spec", "chart", "spec", "sourceRef", "name"), "scaleway"},
		{str(hr, "spec", "values", "groupName"), "acme.scaleway.com"},
		{str(hr, "spec", "values", "secret", "externalSecretName"), "scaleway-dns"},
	} {
		if c.got != c.want {
			t.Errorf("HelmRelease scaleway-certmanager-webhook: %q, want %q", c.got, c.want)
		}
	}
	for _, k := range []string{"accessKey", "secretKey"} {
		if _, set := lookup(hr, "spec", "values", "secret", k); set {
			t.Errorf("HelmRelease scaleway-certmanager-webhook: values.secret.%s is set: credentials never go to Git", k)
		}
	}
	deps := list(hr, "spec", "dependsOn")
	if len(deps) != 1 || str(deps[0], "name") != "cert-manager" || str(deps[0], "namespace") != "cert-manager" {
		t.Errorf("HelmRelease scaleway-certmanager-webhook: dependsOn %v, want cert-manager/cert-manager", deps)
	}
	repos := cloudObjects(t, "dns01", "HelmRepository")
	if len(repos) != 1 || str(repos[0], "metadata", "name") != "scaleway" ||
		str(repos[0], "metadata", "namespace") != "flux-system" || str(repos[0], "spec", "url") != "https://helm.scw.cloud/" {
		t.Errorf("cloud-dns01: want exactly HelmRepository flux-system/scaleway (https://helm.scw.cloud/), got %v", repos)
	}
}

// TestScalewayRepositoryOnlyInDNS01 checks that local and cloud-http01 never
// depend on helm.scw.cloud: the repository is declared by cloud-dns01 only.
func TestScalewayRepositoryOnlyInDNS01(t *testing.T) {
	for _, d := range loadDocs(t) {
		if d.obj["kind"] != "HelmRepository" {
			continue
		}
		if (str(d.obj, "metadata", "name") == "scaleway" || strings.Contains(str(d.obj, "spec", "url"), "helm.scw.cloud")) &&
			!strings.HasPrefix(d.file, cloudDNS01) {
			t.Errorf("%s: HelmRepository %s (%s) outside %s", d.file, str(d.obj, "metadata", "name"), str(d.obj, "spec", "url"), cloudDNS01)
		}
	}
	if n := len(cloudObjects(t, "http01", "HelmRepository")); n != 0 {
		t.Errorf("cloud-http01 declares %d HelmRepositories, want none", n)
	}
}

// cloudPatches returns the spec.patches of the cloud Flux Kustomization name.
func cloudPatches(t *testing.T, name string) []map[string]any {
	t.Helper()
	ks := fluxKustomizations(t, profiles[1])
	k, ok := ks[name]
	if !ok {
		t.Fatalf("cloud lacks Kustomization %s", name)
	}
	return list(k, "spec", "patches")
}

func TestCloudOperatorPullsFromPrivateRegistry(t *testing.T) {
	for _, p := range cloudPatches(t, "product-operator") {
		if str(p, "target", "kind") != "Deployment" || str(p, "target", "name") != "jazo-operator" {
			continue
		}
		var obj map[string]any
		if err := yaml.Unmarshal([]byte(str(p, "patch")), &obj); err != nil {
			t.Fatalf("product-operator patch: %v", err)
		}
		for _, s := range list(obj, "spec", "template", "spec", "imagePullSecrets") {
			if s["name"] == "jazo-registry" {
				return
			}
		}
	}
	t.Error("cloud product-operator has no patch adding imagePullSecrets jazo-registry to Deployment jazo-operator")
}

// TestCloudRoutesAttachToHostListeners applies the JSON patches of the cloud
// Kustomizations to the shared HTTPRoutes (attached to the local listener
// "https") and checks that each lands on the listener of its host.
func TestCloudRoutesAttachToHostListeners(t *testing.T) {
	want := map[string]string{"api": "platform-apps", "auth": "platform-apps", "grafana": "monitoring-configs", "chat": "chat", "console": "product-api"}
	for route, ks := range want {
		var obj map[string]any
		for _, dir := range []string{"platform-core/components/", "platform-core/product/"} {
			for _, d := range docsOf(t, dir, "HTTPRoute") {
				if str(d.obj, "metadata", "name") == route {
					obj = d.obj
				}
			}
		}
		if obj == nil {
			t.Fatalf("no shared HTTPRoute %s under components/ or product/", route)
		}
		patched := 0
		for _, p := range cloudPatches(t, ks) {
			if str(p, "target", "kind") == "HTTPRoute" && str(p, "target", "name") == route {
				obj = applyJSONPatch(t, obj, str(p, "patch"))
				patched++
			}
		}
		refs := list(obj, "spec", "parentRefs")
		if patched == 0 || len(refs) != 1 || str(refs[0], "name") != "jazo" || str(refs[0], "sectionName") != route {
			t.Errorf("cloud %s: HTTPRoute %s is not attached to listener %q of Gateway jazo after %d patches: %v", ks, route, route, patched, refs)
		}
	}
}
