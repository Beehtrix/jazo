// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"
)

// jazo-api, the closed part of the product (ADR 0011), is applied by its own
// Flux Kustomization from this directory, in its own namespace.
const (
	apiDir       = "platform-core/product/api/"
	apiNamespace = "jazo-console"
)

func apiPodSpec(t *testing.T) (map[string]any, map[string]any) {
	t.Helper()
	d := rendered(t, apiDir, "Deployment", "jazo-api")
	if ns := str(d, "metadata", "namespace"); ns != apiNamespace {
		t.Errorf("Deployment jazo-api: namespace %q, want %s", ns, apiNamespace)
	}
	pod := d["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	cs := list(pod, "containers")
	if len(cs) != 1 {
		t.Fatalf("Deployment jazo-api: %d containers, want 1", len(cs))
	}
	return d, pod
}

// The API is reachable from the network: its role has no Secret, anywhere in
// the cluster (D31, the operator grants a per-tenant Role for the key value),
// and no wildcard.
func TestAPI_rbacHasNoSecrets(t *testing.T) {
	cr := rendered(t, apiDir, "ClusterRole", "jazo-api")
	// Per resource: server-side apply, reads and deletion everywhere; `update`
	// on tenants only (the allowedModels read-modify-write shared with the CLI).
	base := []string{"create", "delete", "get", "list", "patch", "watch"}
	want := map[string][]string{
		"apikeys":          base,
		"modeldeployments": base,
		"tenants":          append(slices.Clone(base), "update"),
	}
	got := map[string][]string{}
	for _, r := range list(cr, "rules") {
		groups, resources, verbs := strs(r, "apiGroups"), strs(r, "resources"), strs(r, "verbs")
		for _, s := range append(append(slices.Clone(groups), resources...), verbs...) {
			if s == "*" {
				t.Errorf("ClusterRole jazo-api: wildcard in rule %v", r)
			}
		}
		if slices.Contains(resources, "secrets") || slices.Contains(resources, "secrets/*") {
			t.Errorf("ClusterRole jazo-api grants Secrets: %v", r)
		}
		if !slices.Equal(groups, []string{"jazo.ai"}) {
			t.Errorf("ClusterRole jazo-api: rule %v outside the group jazo.ai", r)
		}
		for _, res := range resources {
			got[res] = append(got[res], verbs...)
		}
	}
	for res, verbs := range got {
		slices.Sort(verbs)
		got[res] = verbs
	}
	for res := range want {
		slices.Sort(want[res])
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ClusterRole jazo-api: verbs per resource %v, want %v", got, want)
	}
	// No other role of the directory (Role, a second ClusterRole) may add rights.
	for kind, want := range map[string]int{"ClusterRole": 1, "ClusterRoleBinding": 1, "Role": 0, "RoleBinding": 0} {
		if n := len(docsOf(t, apiDir, kind)); n != want {
			t.Errorf("%s declares %d %s, want %d: the API's only right is the ClusterRole jazo-api", apiDir, n, kind, want)
		}
	}
	checkNoBoundClusterRoleNamesSecrets(t)
	b := rendered(t, apiDir, "ClusterRoleBinding", "jazo-api")
	subj := list(b, "subjects")
	if str(b, "roleRef", "name") != "jazo-api" || str(b, "roleRef", "kind") != "ClusterRole" ||
		len(subj) != 1 || str(subj[0], "kind") != "ServiceAccount" || str(subj[0], "name") != "jazo-api" || str(subj[0], "namespace") != apiNamespace {
		t.Errorf("ClusterRoleBinding jazo-api: %v", b)
	}
}

// checkNoBoundClusterRoleNamesSecrets (run by TestAPI_rbacHasNoSecrets): whatever binds the ServiceAccount jazo-api, in any file of platform-core
// (ClusterRoleBinding, or RoleBinding to a ClusterRole), no ClusterRole it
// reaches names Secrets: its only access to them is the namespaced Role the
// operator creates in each tenant namespace (Task 6).
func checkNoBoundClusterRoleNamesSecrets(t *testing.T) {
	t.Helper()
	docs := loadDocs(t)
	roles := map[string]map[string]any{}
	for _, d := range docs {
		if d.obj["kind"] == "ClusterRole" {
			roles[str(d.obj, "metadata", "name")] = d.obj
		}
	}
	bound := map[string]bool{}
	for _, d := range docs {
		if k := d.obj["kind"]; k != "ClusterRoleBinding" && k != "RoleBinding" {
			continue
		}
		for _, s := range list(d.obj, "subjects") {
			if str(s, "kind") == "ServiceAccount" && str(s, "name") == "jazo-api" && str(s, "namespace") == apiNamespace && str(d.obj, "roleRef", "kind") == "ClusterRole" {
				bound[str(d.obj, "roleRef", "name")] = true
			}
		}
	}
	if !bound["jazo-api"] {
		t.Errorf("no binding of ClusterRole jazo-api to the ServiceAccount: found %v", bound)
	}
	for name := range bound {
		cr, ok := roles[name]
		if !ok {
			t.Errorf("ClusterRole %s, bound to jazo-api, is not in platform-core: it cannot be checked", name)
			continue
		}
		for _, r := range list(cr, "rules") {
			for _, res := range strs(r, "resources") {
				if res == "*" || res == "secrets" || strings.HasPrefix(res, "secrets/") {
					t.Errorf("ClusterRole %s (bound to jazo-api) names %q in %v", name, res, r)
				}
			}
		}
	}
}

// Only the Envoy pods of the Gateway jazo reach the API port: a pod of a
// tenant namespace does not (e2e checks it from tenant-default).
func TestAPI_networkPolicyOnlyFromGateway(t *testing.T) {
	np := rendered(t, apiDir, "NetworkPolicy", "jazo-api")
	if ns := str(np, "metadata", "namespace"); ns != apiNamespace {
		t.Errorf("NetworkPolicy jazo-api: namespace %q", ns)
	}
	if s := str(np, "spec", "podSelector", "matchLabels", "app.kubernetes.io/name"); s != "jazo-api" {
		t.Errorf("NetworkPolicy jazo-api: podSelector %q", s)
	}
	if types := strs(np, "spec", "policyTypes"); !slices.Equal(types, []string{"Ingress"}) {
		t.Errorf("NetworkPolicy jazo-api: policyTypes %v", types)
	}
	rules := list(np, "spec", "ingress")
	if len(rules) != 1 {
		t.Fatalf("NetworkPolicy jazo-api: %d ingress rules, want 1", len(rules))
	}
	ports := list(rules[0], "ports")
	if len(ports) != 1 || fmt.Sprint(ports[0]["port"]) != "8080" {
		t.Errorf("NetworkPolicy jazo-api: ports %v, want 8080 only", ports)
	}
	from := list(rules[0], "from")
	if len(from) != 1 {
		t.Fatalf("NetworkPolicy jazo-api: %d sources, want 1 (the Envoy pods)", len(from))
	}
	// Envoy Gateway runs the data plane of the Gateway jazo-gateway/jazo in its
	// own namespace; the pods carry the owning Gateway in their labels.
	f := from[0]
	if ns := str(f, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name"); ns != "envoy-gateway-system" {
		t.Errorf("NetworkPolicy jazo-api: source namespace %q, want envoy-gateway-system", ns)
	}
	if n, ns := str(f, "podSelector", "matchLabels", "gateway.envoyproxy.io/owning-gateway-name"), str(f, "podSelector", "matchLabels", "gateway.envoyproxy.io/owning-gateway-namespace"); n != "jazo" || ns != "jazo-gateway" {
		t.Errorf("NetworkPolicy jazo-api: source pods name=%q namespace=%q, want the Envoy pods of jazo-gateway/jazo", n, ns)
	}
}

func TestAPI_podIsHardened(t *testing.T) {
	d, pod := apiPodSpec(t)
	if r := fmt.Sprint(d["spec"].(map[string]any)["replicas"]); r != "1" {
		t.Errorf("Deployment jazo-api: replicas %s, want 1", r)
	}
	if str(pod, "serviceAccountName") != "jazo-api" {
		t.Errorf("Deployment jazo-api: serviceAccountName %q", str(pod, "serviceAccountName"))
	}
	if v, _ := lookup(pod, "securityContext", "runAsNonRoot"); v != true {
		t.Error("Deployment jazo-api: pod runAsNonRoot is not true")
	}
	if fmt.Sprint(pod["securityContext"].(map[string]any)["runAsUser"]) != "65532" {
		t.Error("Deployment jazo-api: runAsUser is not 65532")
	}
	if fmt.Sprint(pod["securityContext"].(map[string]any)["runAsGroup"]) != "65532" {
		t.Error("Deployment jazo-api: runAsGroup is not 65532")
	}
	// The API talks to the Kubernetes API: it needs its service account token.
	if v, ok := pod["automountServiceAccountToken"]; ok && v == false {
		t.Error("Deployment jazo-api: automountServiceAccountToken is false, the API cannot reach the Kubernetes API")
	}
	if str(pod, "securityContext", "seccompProfile", "type") != "RuntimeDefault" {
		t.Error("Deployment jazo-api: seccompProfile is not RuntimeDefault")
	}
	c := list(pod, "containers")[0]
	if v, _ := lookup(c, "securityContext", "readOnlyRootFilesystem"); v != true {
		t.Error("jazo-api: readOnlyRootFilesystem is not true")
	}
	if v, _ := lookup(c, "securityContext", "allowPrivilegeEscalation"); v != false {
		t.Error("jazo-api: allowPrivilegeEscalation is not false")
	}
	if drop := strs(c, "securityContext", "capabilities", "drop"); !slices.Equal(drop, []string{"ALL"}) {
		t.Errorf("jazo-api: capabilities.drop %v, want [ALL]", drop)
	}
	if str(c, "image") != "${JAZO_API_IMAGE}" {
		t.Errorf("jazo-api: image %q, want ${JAZO_API_IMAGE}", str(c, "image"))
	}
	// Memory budget of the milestone in the local profile: at most 64 Mi requested.
	for _, f := range []struct {
		path []string
		want string
	}{
		{[]string{"resources", "requests", "cpu"}, "20m"},
		{[]string{"resources", "requests", "memory"}, "32Mi"},
		{[]string{"resources", "limits", "memory"}, "128Mi"},
	} {
		got := str(c, f.path...)
		if got == "" {
			t.Errorf("jazo-api: %v is not set, want %s", f.path, f.want)
			continue
		}
		q, want := resource.MustParse(got), resource.MustParse(f.want)
		if q.Cmp(want) != 0 {
			t.Errorf("jazo-api: %v = %q, want %s", f.path, got, f.want)
		}
	}
	for _, probe := range []string{"livenessProbe", "readinessProbe"} {
		if p := str(c, probe, "httpGet", "path"); p != "/healthz" {
			t.Errorf("jazo-api: %s path %q, want /healthz", probe, p)
		}
	}
	// Stateless and secret-free: no Secret volume, no environment copied from
	// the cluster variables.
	for _, v := range list(pod, "volumes") {
		if _, ok := v["secret"]; ok {
			t.Errorf("jazo-api mounts a Secret volume: %v", v)
		}
	}
	if _, ok := c["envFrom"]; ok {
		t.Error("jazo-api has envFrom: it reads no cluster variable")
	}
	wantArgs := []string{
		"--issuer-url=https://auth.${JAZO_DOMAIN}:${JAZO_HTTPS_PORT}/realms/jazo",
		"--jwks-url=http://keycloak-service.jazo-auth.svc:8080/realms/jazo/protocol/openid-connect/certs",
		"--loki-url=http://jazo-audit-loki.jazo-monitoring.svc:3100",
		"--prometheus-url=http://kube-prometheus-stack-prometheus.jazo-monitoring.svc:9090",
		"--grafana-url=https://grafana.${JAZO_DOMAIN}:${JAZO_HTTPS_PORT}/",
	}
	args := strs(c, "args")
	for _, a := range wantArgs {
		if !slices.Contains(args, a) {
			t.Errorf("jazo-api: args %v lack %s", args, a)
		}
	}
}

// The catalogue ConfigMap carries its content hash, like the operator's: a
// changed catalogue rolls the pod.
func TestAPI_catalogConfigMapRollsThePod(t *testing.T) {
	var k struct {
		ConfigMapGenerator []struct {
			Name    string   `json:"name"`
			Files   []string `json:"files"`
			Options struct {
				DisableNameSuffixHash bool `json:"disableNameSuffixHash"`
			} `json:"options"`
		} `json:"configMapGenerator"`
	}
	if err := yaml.Unmarshal(readEmbedded(t, apiDir+"kustomization.yaml"), &k); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range k.ConfigMapGenerator {
		if g.Name != "jazo-catalog" {
			continue
		}
		found = true
		if g.Options.DisableNameSuffixHash {
			t.Error("configMapGenerator jazo-catalog disables the name suffix hash")
		}
		if !slices.Equal(g.Files, []string{"catalog.yaml=../../models/catalog.yaml"}) {
			t.Errorf("configMapGenerator jazo-catalog files %v", g.Files)
		}
	}
	if !found {
		t.Error("no configMapGenerator named jazo-catalog in product/api/kustomization.yaml")
	}
}

func TestAPI_routeServesTheWholeConsoleHost(t *testing.T) {
	r := rendered(t, apiDir, "HTTPRoute", "console")
	if hosts := strs(r, "spec", "hostnames"); !slices.Equal(hosts, []string{"console.${JAZO_DOMAIN}"}) {
		t.Errorf("HTTPRoute console: hostnames %v", hosts)
	}
	refs := list(r, "spec", "parentRefs")
	if len(refs) != 1 || str(refs[0], "name") != "jazo" || str(refs[0], "namespace") != "jazo-gateway" || str(refs[0], "sectionName") != "https" {
		t.Errorf("HTTPRoute console: parentRefs %v, want the local listener https of jazo-gateway/jazo", refs)
	}
	rules := list(r, "spec", "rules")
	if len(rules) != 1 {
		t.Fatalf("HTTPRoute console: %d rules, want 1", len(rules))
	}
	if _, ok := rules[0]["matches"]; ok {
		t.Error("HTTPRoute console: matches restrict the host: the console (J3c) is served on the same host")
	}
	be := list(rules[0], "backendRefs")
	if len(be) != 1 || str(be[0], "name") != "jazo-api" || fmt.Sprint(be[0]["port"]) != "8080" {
		t.Errorf("HTTPRoute console: backendRefs %v", be)
	}
}

func TestAPI_namespaceInInfraControllers(t *testing.T) {
	rendered(t, "platform-core/infrastructure/controllers/", "Namespace", apiNamespace)
}

func TestAPI_cloudPullsFromPrivateRegistry(t *testing.T) {
	for _, p := range cloudPatches(t, "product-api") {
		if str(p, "target", "kind") != "Deployment" || str(p, "target", "name") != "jazo-api" {
			continue
		}
		var obj map[string]any
		if err := yaml.Unmarshal([]byte(str(p, "patch")), &obj); err != nil {
			t.Fatalf("product-api patch: %v", err)
		}
		for _, s := range list(obj, "spec", "template", "spec", "imagePullSecrets") {
			if s["name"] == "jazo-registry" {
				return
			}
		}
	}
	t.Error("cloud product-api has no patch adding imagePullSecrets jazo-registry to Deployment jazo-api")
}

// The API labels its amounts with the currency of the cost model: the
// Deployment passes COST_CURRENCY (published in jazo-cluster-vars) to it.
func TestAPI_passesTheCostCurrency(t *testing.T) {
	_, pod := apiPodSpec(t)
	c := list(pod, "containers")[0]
	if !slices.Contains(strs(c, "args"), "--cost-currency=${COST_CURRENCY:=EUR}") {
		t.Errorf("Deployment jazo-api: args %v lack --cost-currency=${COST_CURRENCY:=EUR}", strs(c, "args"))
	}
}
