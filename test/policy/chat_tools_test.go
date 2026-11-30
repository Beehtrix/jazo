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

	"jazo.ai/platform/internal/chattools"
)

const operatorDir = "platform-core/product/operator/"

// The tool servers are declared without secret, created once by Flux and
// then owned by `jazo chat tool`; the default is jazo-platform for the admins.
func TestChatTools_configMap(t *testing.T) {
	cm := rendered(t, chatComponentDir, "ConfigMap", chattools.ConfigMap)
	if ns := str(cm, "metadata", "namespace"); ns != chattools.Namespace {
		t.Errorf("%s: namespace %q", chattools.ConfigMap, ns)
	}
	if a := str(cm, "metadata", "annotations", "kustomize.toolkit.fluxcd.io/ssa"); a != "IfNotPresent" {
		t.Errorf("%s: ssa annotation %q, want IfNotPresent (Flux must not revert the CLI)", chattools.ConfigMap, a)
	}
	data := str(cm, "data", chattools.ConfigMapKey)
	servers, err := chattools.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := []chattools.Server{chattools.Platform()}; !reflect.DeepEqual(servers, want) {
		t.Errorf("%s: servers %+v, want %+v", chattools.ConfigMap, servers, want)
	}
	for _, k := range []string{`"key"`, `"token"`, "jzmcp-", "Bearer "} {
		if strings.Contains(data, k) {
			t.Errorf("%s: carries %s; tokens belong to Secrets", chattools.ConfigMap, k)
		}
	}
}

// TOOL_SERVER_CONNECTIONS embeds the tokens: it comes from the operator's
// Secret (extraEnvFrom), never from a literal or a ConfigMap.
func TestChatTools_connectionsFromSecretOnly(t *testing.T) {
	hr := rendered(t, chatComponentDir, "HelmRelease", "open-webui")
	if _, set := openWebUIEnv(t, hr)[chattools.EnvConnections]; set {
		t.Errorf("open-webui: env %s set in the HelmRelease; it belongs to Secret %s", chattools.EnvConnections, connectionsSecret)
	}
	for _, from := range list(hr, "spec", "values", "extraEnvFrom") {
		if _, cm := from["configMapRef"]; cm {
			t.Errorf("open-webui: extraEnvFrom %v loads a ConfigMap", from)
		}
	}
	if v, ok := lookup(hr, "spec", "values", "envFrom"); ok {
		t.Errorf("open-webui: envFrom %v; only extraEnvFrom from Secret %s", v, connectionsSecret)
	}
}

func TestChatTools_operatorServesMCP(t *testing.T) {
	d := rendered(t, operatorDir, "Deployment", "jazo-operator")
	pod := d["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	c := list(pod, "containers")[0]
	args := strs(c, "args")
	if !slices.Contains(args, "--mcp-bind-address=:8090") || !slices.Contains(args, "--mcp-token-file=/var/run/secrets/jazo/mcp/token") {
		t.Errorf("operator args %v lack the MCP server flags", args)
	}
	var port bool
	for _, p := range list(c, "ports") {
		if str(p, "name") == "mcp" && fmt.Sprint(p["containerPort"]) == "8090" {
			port = true
		}
	}
	if !port {
		t.Error("operator: no container port mcp 8090")
	}
	var mounted bool
	for _, m := range list(c, "volumeMounts") {
		if str(m, "mountPath") == "/var/run/secrets/jazo/mcp" {
			for _, v := range list(pod, "volumes") {
				if str(v, "name") == str(m, "name") && str(v, "secret", "secretName") == "jazo-platform-mcp" {
					mounted = true
				}
			}
		}
	}
	if !mounted {
		t.Error("operator: /var/run/secrets/jazo/mcp is not the Secret jazo-platform-mcp")
	}
	// The CI runner (2 vCPU) is near full: the MCP server adds no CPU request.
	cpu := str(c, "resources", "requests", "cpu")
	if q, ceiling := resource.MustParse(cpu), resource.MustParse("50m"); cpu == "" || q.Cmp(ceiling) > 0 {
		t.Errorf("operator: CPU request %q, want at most 50m", cpu)
	}

	svc := rendered(t, operatorDir, "Service", "jazo-platform-mcp")
	ports := list(svc, "spec", "ports")
	if len(ports) != 1 || fmt.Sprint(ports[0]["port"]) != "8090" || str(ports[0], "targetPort") != "mcp" {
		t.Errorf("Service jazo-platform-mcp: ports %v", ports)
	}
	if s := str(svc, "spec", "selector", "app.kubernetes.io/name"); s != "jazo-operator" {
		t.Errorf("Service jazo-platform-mcp: selector %q", s)
	}
	want := fmt.Sprintf("http://%s.%s.svc:%v/mcp", str(svc, "metadata", "name"), str(svc, "metadata", "namespace"), ports[0]["port"])
	if chattools.PlatformURL != want {
		t.Errorf("chattools.PlatformURL %s, want the Service URL %s", chattools.PlatformURL, want)
	}
}

// Only the Open WebUI pods reach the MCP port; the other ports keep their
// sources (Prometheus, kubelet probes).
func TestChatTools_networkPolicy(t *testing.T) {
	np := rendered(t, operatorDir, "NetworkPolicy", "jazo-platform-mcp")
	if s := str(np, "spec", "podSelector", "matchLabels", "app.kubernetes.io/name"); s != "jazo-operator" {
		t.Errorf("NetworkPolicy: podSelector %q", s)
	}
	if types := strs(np, "spec", "policyTypes"); !slices.Equal(types, []string{"Ingress"}) {
		t.Errorf("NetworkPolicy: policyTypes %v", types)
	}
	// The labels of the Open WebUI pods: chart open-webui 18.0.0 sets
	// app.kubernetes.io/instance to the release name, the HelmRelease name.
	hr := rendered(t, chatComponentDir, "HelmRelease", "open-webui")
	for _, k := range []string{"releaseName", "targetNamespace"} {
		if v, ok := lookup(hr, "spec", k); ok {
			t.Errorf("open-webui: spec.%s %v changes the release name, hence the pod labels the NetworkPolicy selects", k, v)
		}
	}
	var mcpRules int
	for _, r := range list(np, "spec", "ingress") {
		ports := list(r, "ports")
		if len(ports) == 0 {
			t.Errorf("NetworkPolicy: rule %v opens every port", r)
		}
		var opensMCP bool
		for _, p := range ports {
			if fmt.Sprint(p["port"]) == "8090" || p["port"] == "mcp" {
				opensMCP = true
			}
		}
		if !opensMCP {
			continue
		}
		mcpRules++
		from := list(r, "from")
		if len(from) != 1 || len(ports) != 1 {
			t.Errorf("NetworkPolicy: MCP rule %v, want one source and the MCP port only", r)
			continue
		}
		f := from[0]
		if ns := str(f, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name"); ns != chatNamespace {
			t.Errorf("NetworkPolicy: MCP source namespace %q", ns)
		}
		if i, c := str(f, "podSelector", "matchLabels", "app.kubernetes.io/instance"), str(f, "podSelector", "matchLabels", "app.kubernetes.io/component"); i != str(hr, "metadata", "name") || c != "open-webui" {
			t.Errorf("NetworkPolicy: MCP source pods instance=%q component=%q, want the Open WebUI pods", i, c)
		}
	}
	if mcpRules != 1 {
		t.Errorf("NetworkPolicy: %d rules open the MCP port, want 1", mcpRules)
	}
}

// The ConfigMaps are read in jazo-chat only (Role), never cluster-wide.
func TestChatTools_operatorReadsConfigMapsOfChatOnly(t *testing.T) {
	cr := rendered(t, operatorDir, "ClusterRole", "jazo-operator")
	for _, r := range list(cr, "rules") {
		if slices.Contains(strs(r, "resources"), "configmaps") {
			t.Errorf("ClusterRole: configmaps rule %v; use the Role of jazo-chat", r)
		}
	}
	role := rendered(t, operatorDir, "Role", "jazo-operator-chat-tools")
	if ns := str(role, "metadata", "namespace"); ns != chatNamespace {
		t.Errorf("Role: namespace %q", ns)
	}
	rules := list(role, "rules")
	if len(rules) != 1 || !slices.Equal(strs(rules[0], "resources"), []string{"configmaps"}) ||
		!slices.Equal(strs(rules[0], "verbs"), []string{"get", "list", "watch"}) {
		t.Errorf("Role: rules %v, want configmaps get, list, watch", rules)
	}
	rb := rendered(t, operatorDir, "RoleBinding", "jazo-operator-chat-tools")
	subj := list(rb, "subjects")
	if str(rb, "metadata", "namespace") != chatNamespace || str(rb, "roleRef", "kind") != "Role" || str(rb, "roleRef", "name") != "jazo-operator-chat-tools" ||
		len(subj) != 1 || str(subj[0], "name") != "jazo-operator" || str(subj[0], "namespace") != "jazo-product" {
		t.Errorf("RoleBinding: %v", rb)
	}
}
