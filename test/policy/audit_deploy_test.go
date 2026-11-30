// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"fmt"
	"path"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"jazo.ai/platform/internal/config"
)

const (
	auditDir         = "platform-core/components/audit/"
	auditLoki        = "jazo-audit-loki"
	auditCollector   = "jazo-audit-collector"
	auditConfigMap   = "jazo-audit-collector-config"
	auditCallback    = "jazo_audit"
	auditEndpoint    = "http://jazo-audit-collector.jazo-monitoring.svc:8088/audit"
	monitoringNS     = "jazo-monitoring"
	litellmConfigDir = "platform-core/components/"
)

// TestAudit_notExposed checks that no HTTPRoute sends traffic to a Service of
// the audit journal, and that neither chart creates an ingress, a route or a
// gateway of its own.
func TestAudit_notExposed(t *testing.T) {
	routes := 0
	for _, d := range loadDocs(t) {
		if d.obj["kind"] != "HTTPRoute" {
			continue
		}
		routes++
		for _, r := range list(d.obj, "spec", "rules") {
			for _, b := range list(r, "backendRefs") {
				if n, _ := b["name"].(string); strings.HasPrefix(n, "jazo-audit-") {
					t.Errorf("%s: HTTPRoute %s exposes Service %s", d.file, str(d.obj, "metadata", "name"), n)
				}
			}
		}
	}
	if routes == 0 {
		t.Fatal("no HTTPRoute found: embed is empty or broken")
	}
	loki := rendered(t, auditDir, "HelmRelease", auditLoki)
	for _, p := range [][]string{{"ingress", "enabled"}, {"route", "enabled"}} {
		if v, ok := lookup(loki, append([]string{"spec", "values"}, p...)...); ok && v != false {
			t.Errorf("HelmRelease %s: %s = %v, want false or unset", auditLoki, strings.Join(p, "."), v)
		}
	}
	if v, _ := lookup(loki, "spec", "values", "gateway", "enabled"); v != false {
		t.Errorf("HelmRelease %s: gateway.enabled = %v, want false (enabled by default in the chart)", auditLoki, v)
	}
	col := rendered(t, auditDir, "HelmRelease", auditCollector)
	for _, p := range [][]string{{"ingress", "enabled"}, {"httproute", "enabled"}} {
		if v, ok := lookup(col, append([]string{"spec", "values"}, p...)...); ok && v != false {
			t.Errorf("HelmRelease %s: %s = %v, want false or unset", auditCollector, strings.Join(p, "."), v)
		}
	}
	for _, r := range []map[string]any{loki, col} {
		if s := str(r, "spec", "values", "service", "type"); s != "" && s != "ClusterIP" {
			t.Errorf("HelmRelease %s: service.type %q", str(r, "metadata", "name"), s)
		}
	}
}

// TestAudit_lokiLabels checks that the only resource attributes Loki promotes
// to index labels are tenant and status (service_name is Loki's own), and
// that no scope or log attribute becomes a label.
func TestAudit_lokiLabels(t *testing.T) {
	hr := rendered(t, auditDir, "HelmRelease", auditLoki)
	otlp, _ := lookup(hr, "spec", "values", "loki", "limits_config", "otlp_config")
	m, _ := otlp.(map[string]any)
	if m == nil {
		t.Fatalf("HelmRelease %s: no loki.limits_config.otlp_config", auditLoki)
	}
	var labels []string
	for section, v := range m {
		sm, _ := v.(map[string]any)
		if section != "resource_attributes" {
			if strings.Contains(fmt.Sprint(sm), "index_label") {
				t.Errorf("otlp_config.%s promotes attributes to index labels: %v", section, sm)
			}
			continue
		}
		for _, c := range list(sm, "attributes_config") {
			if c["action"] != "index_label" {
				continue
			}
			if c["regex"] != nil {
				t.Errorf("otlp_config.resource_attributes: index_label by regex %v", c["regex"])
			}
			labels = append(labels, strs(c, "attributes")...)
		}
	}
	sort.Strings(labels)
	if !slices.Equal(labels, []string{"status", "tenant"}) {
		t.Errorf("Loki index labels %v, want exactly [status tenant]", labels)
	}
	// The default list of promoted attributes stays Loki's; the collector
	// removes every resource attribute but service.name, tenant and status.
	if v, ok := lookup(hr, "spec", "values", "loki", "distributor", "otlp_config"); ok {
		t.Errorf("loki.distributor.otlp_config is set (%v): the promoted attributes are declared in limits_config only", v)
	}
	if v, ok := lookup(hr, "spec", "values", "loki", "structuredConfig"); ok {
		t.Errorf("loki.structuredConfig is set (%v): it would replace the configuration checked here", v)
	}
	// Retention and deletion (jazo audit erase).
	for p, want := range map[string]any{
		"loki.limits_config.retention_period":          "${AUDIT_RETENTION:=" + strconv.Itoa(config.DefaultAuditRetentionDays*24) + "h}",
		"loki.limits_config.deletion_mode":             "filter-and-delete",
		"loki.compactor.retention_enabled":             true,
		"loki.compactor.delete_request_store":          "filesystem",
		"loki.analytics.reporting_enabled":             false,
		"loki.auth_enabled":                            false,
		"loki.limits_config.allow_structured_metadata": true,
	} {
		if got, _ := lookup(hr, append([]string{"spec", "values"}, strings.Split(p, ".")...)...); got != want {
			t.Errorf("HelmRelease %s: %s = %v, want %v", auditLoki, p, got, want)
		}
	}
}

// litellmProxyConfig returns proxy_config of the LiteLLM values ConfigMap.
func litellmProxyConfig(t *testing.T) map[string]any {
	t.Helper()
	cm := rendered(t, litellmConfigDir, "ConfigMap", "litellm-proxy-config")
	var v map[string]any
	if err := yaml.Unmarshal([]byte(str(cm, "data", "values.yaml")), &v); err != nil {
		t.Fatalf("litellm-proxy-config values.yaml: %v", err)
	}
	pc, _ := v["proxy_config"].(map[string]any)
	if pc == nil {
		t.Fatal("litellm-proxy-config: no proxy_config")
	}
	return pc
}

// TestAudit_litellmRedactionOn checks that LiteLLM redacts prompts and
// responses from every logging payload and keeps them out of its spend logs.
func TestAudit_litellmRedactionOn(t *testing.T) {
	pc := litellmProxyConfig(t)
	if v, _ := lookup(pc, "litellm_settings", "turn_off_message_logging"); v != true {
		t.Errorf("litellm_settings.turn_off_message_logging = %v, want true", v)
	}
	if v, _ := lookup(pc, "general_settings", "store_prompts_in_spend_logs"); v != false {
		t.Errorf("general_settings.store_prompts_in_spend_logs = %v, want false", v)
	}
}

// TestAudit_litellmCallback checks that LiteLLM posts every call, success and
// failure, to the collector: the generic_api logger jazo_audit is listed in
// litellm_settings.callbacks (both event kinds; v1.108.2 never hands the
// events of the proxy's async calls to a generic_api logger listed in
// success_callback or failure_callback), and its token header comes from the
// Secret litellm-audit.
func TestAudit_litellmCallback(t *testing.T) {
	pc := litellmProxyConfig(t)
	if cbs := strs(pc, "litellm_settings", "callbacks"); !slices.Contains(cbs, auditCallback) || !slices.Contains(cbs, "prometheus") {
		t.Errorf("litellm_settings.callbacks = %v, want prometheus and %s", cbs, auditCallback)
	}
	for _, k := range []string{"success_callback", "failure_callback"} {
		if v, ok := lookup(pc, "litellm_settings", k); ok {
			t.Errorf("litellm_settings.%s = %v: %s must be listed in callbacks only", k, v, auditCallback)
		}
	}
	cs, _ := lookup(pc, "callback_settings", auditCallback)
	m, _ := cs.(map[string]any)
	for k, want := range map[string]any{
		"callback_type": "generic_api",
		"endpoint":      auditEndpoint,
		"log_format":    "ndjson",
	} {
		if m[k] != want {
			t.Errorf("callback_settings.%s.%s = %v, want %v", auditCallback, k, m[k], want)
		}
	}
	if ct, _ := lookup(m, "headers", "Content-Type"); ct != "application/x-ndjson" {
		t.Errorf("callback_settings.%s.headers.Content-Type = %v", auditCallback, ct)
	}
	if h, _ := lookup(m, "headers"); strings.Contains(strings.ToLower(fmt.Sprint(h)), "token") {
		t.Errorf("callback_settings.%s.headers carries a token (%v): it comes from GENERIC_LOGGER_HEADERS", auditCallback, h)
	}
	if ev := strs(m, "event_types"); !slices.Equal(ev, []string{"llm_api_success", "llm_api_failure"}) {
		t.Errorf("callback_settings.%s.event_types = %v", auditCallback, ev)
	}
	hr := rendered(t, litellmConfigDir, "HelmRelease", "litellm")
	if s := strs(hr, "spec", "values", "environmentSecrets"); !slices.Equal(s, []string{"litellm-secrets", "litellm-audit"}) {
		t.Errorf("HelmRelease litellm: environmentSecrets = %v, want [litellm-secrets litellm-audit]", s)
	}
	// The migrations Job runs up to 4 minutes: the default 5-minute Helm
	// wait would uninstall (install) or roll back (upgrade) a healthy release.
	if v := str(hr, "spec", "timeout"); v != "10m" {
		t.Errorf("HelmRelease litellm: spec.timeout = %q, want 10m", v)
	}
}

// TestAudit_networkPoliciesPresent checks that an ingress policy selects the
// Loki pods and another the collector pods, with the sources of the design.
func TestAudit_networkPoliciesPresent(t *testing.T) {
	var loki, col map[string]any
	for _, obj := range renderKustomization(t, auditDir) {
		if obj["kind"] != "NetworkPolicy" {
			continue
		}
		if ns := str(obj, "metadata", "namespace"); ns != monitoringNS {
			t.Errorf("NetworkPolicy %s: namespace %q", str(obj, "metadata", "name"), ns)
		}
		if !slices.Equal(strs(obj, "spec", "policyTypes"), []string{"Ingress"}) {
			t.Errorf("NetworkPolicy %s: policyTypes %v, want [Ingress]", str(obj, "metadata", "name"), strs(obj, "spec", "policyTypes"))
		}
		switch str(obj, "spec", "podSelector", "matchLabels", "app.kubernetes.io/instance") {
		case auditLoki:
			if str(obj, "spec", "podSelector", "matchLabels", "app.kubernetes.io/name") == "loki" {
				loki = obj
			}
		case auditCollector:
			col = obj
		default:
			t.Errorf("NetworkPolicy %s selects other pods of %s: %v", str(obj, "metadata", "name"), monitoringNS, obj["spec"])
		}
	}
	if loki == nil || col == nil {
		t.Fatalf("NetworkPolicies of %s: Loki selected %t, collector selected %t, want both", auditDir, loki != nil, col != nil)
	}
	// Loki (no authentication): 3100 from the collector pods, which write
	// the entries, from the Grafana pods (datasource jazo-loki) and from the
	// pods of jazo-api in jazo-console (read routes of the API), exactly:
	// never every pod of the namespace, never Prometheus; any other rule only
	// admits Loki. The third source is ONE from element holding both the
	// namespaceSelector and the podSelector (a list of two elements would
	// open the port to the whole namespace jazo-console).
	apiSources := map[string]map[string]any{
		"collector": {
			"app.kubernetes.io/name":     "opentelemetry-collector",
			"app.kubernetes.io/instance": auditCollector,
		},
		"grafana": grafanaPods,
		"jazo-api": {
			"app.kubernetes.io/name": "jazo-api",
		},
	}
	api := map[string]int{}
	for _, r := range list(loki, "spec", "ingress") {
		from := list(r, "from")
		if len(from) == 0 {
			t.Errorf("Loki NetworkPolicy: rule %v admits every source", r)
		}
		for _, f := range from {
			if f["ipBlock"] != nil {
				t.Errorf("Loki NetworkPolicy: source %v is an address block", f)
			}
			if ns, ok := f["namespaceSelector"]; ok {
				want := map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": "jazo-console"}}
				if !reflect.DeepEqual(ns, want) || len(list(f, "podSelector", "matchExpressions")) != 0 || f["podSelector"] == nil {
					t.Errorf("Loki NetworkPolicy: source %v outside the selected pods of %s, and not the jazo-api pods of jazo-console", f, monitoringNS)
				}
			}
		}
		ports := list(r, "ports")
		if len(ports) == 1 && fmt.Sprint(ports[0]["port"]) == "3100" {
			sel, _ := lookup(from[0], "podSelector", "matchLabels")
			matched := ""
			for name, want := range apiSources {
				_, hasNS := from[0]["namespaceSelector"]
				if len(from) == 1 && reflect.DeepEqual(sel, want) && len(list(from[0], "podSelector", "matchExpressions")) == 0 && hasNS == (name == "jazo-api") {
					matched = name
				}
			}
			if matched == "" {
				t.Errorf("Loki NetworkPolicy: 3100 rule %v, want the collector pods, the Grafana pods or the jazo-api pods of jazo-console only (%v)", r, apiSources)
				continue
			}
			api[matched]++
			continue
		}
		for _, f := range from {
			if _, ok := f["namespaceSelector"]; ok || str(f, "podSelector", "matchLabels", "app.kubernetes.io/instance") != auditLoki {
				t.Errorf("Loki NetworkPolicy: rule %v admits other pods than Loki on other ports", r)
			}
		}
	}
	if api["collector"] != 1 || api["grafana"] != 1 || api["jazo-api"] != 1 || len(api) != 3 {
		t.Errorf("Loki NetworkPolicy: rules opening 3100 %v, want one for the collector, one for Grafana and one for jazo-api", api)
	}
	// Chart 0.178.3 labels the pods app.kubernetes.io/instance with the Helm
	// release name, the HelmRelease name unless releaseName or
	// targetNamespace change it.
	col0 := rendered(t, auditDir, "HelmRelease", auditCollector)
	for _, k := range []string{"releaseName", "targetNamespace"} {
		if v, ok := lookup(col0, "spec", k); ok {
			t.Errorf("HelmRelease %s: spec.%s %v changes the pod labels the Loki NetworkPolicy selects", auditCollector, k, v)
		}
	}
	// Collector: 8088 from the LiteLLM pods of jazo-gateway only.
	audit := 0
	for _, r := range list(col, "spec", "ingress") {
		ports := list(r, "ports")
		if len(ports) == 0 {
			t.Errorf("collector NetworkPolicy: rule %v opens every port", r)
		}
		for _, p := range ports {
			if fmt.Sprint(p["port"]) != "8088" {
				continue
			}
			audit++
			from := list(r, "from")
			if len(from) != 1 || len(ports) != 1 ||
				str(from[0], "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name") != "jazo-gateway" ||
				str(from[0], "podSelector", "matchLabels", "app.kubernetes.io/name") != "litellm" ||
				str(from[0], "podSelector", "matchLabels", "app.kubernetes.io/instance") != "litellm" {
				t.Errorf("collector NetworkPolicy: rule %v, want 8088 from the LiteLLM pods of jazo-gateway only", r)
			}
		}
	}
	if audit != 1 {
		t.Errorf("collector NetworkPolicy: %d rules open 8088, want 1", audit)
	}
}

// TestAudit_substitutionEnabled checks, in both profiles, that every Flux
// Kustomization applying the audit collector ConfigMap substitutes the
// cluster variables: without it, $${env:JAZO_AUDIT_TOKEN} reaches the
// collector as a literal and the required header becomes a publicly known
// string.
func TestAudit_substitutionEnabled(t *testing.T) {
	for _, dir := range profiles {
		applying := 0
		for name, ks := range fluxKustomizations(t, dir) {
			p := str(ks, "spec", "path")
			if p == "" || strings.Contains(p, "${") {
				continue
			}
			root := path.Clean("platform-core/"+strings.TrimPrefix(p, "./")) + "/"
			found := false
			for _, obj := range renderKustomization(t, root) {
				if obj["kind"] == "ConfigMap" && str(obj, "metadata", "name") == auditConfigMap {
					found = true
				}
			}
			if !found {
				continue
			}
			applying++
			subst := false
			for _, s := range list(ks, "spec", "postBuild", "substituteFrom") {
				if s["kind"] == "ConfigMap" && s["name"] == "jazo-cluster-vars" {
					subst = true
				}
			}
			if !subst {
				t.Errorf("%s: Kustomization %s applies %s without postBuild.substituteFrom ConfigMap jazo-cluster-vars", dir, name, auditConfigMap)
			}
		}
		if applying == 0 {
			t.Errorf("%s: no Flux Kustomization applies %s", dir, auditConfigMap)
		}
	}
	// The ConfigMap is not marked as excluded from substitution.
	cm := rendered(t, auditDir, "ConfigMap", auditConfigMap)
	if v := str(cm, "metadata", "annotations", "kustomize.toolkit.fluxcd.io/substitute"); v == "disabled" {
		t.Errorf("ConfigMap %s: substitution disabled", auditConfigMap)
	}
}

// TestAudit_pinned checks the charts, images and repositories of the audit
// journal against VERSIONS.md.
func TestAudit_pinned(t *testing.T) {
	for _, c := range []struct{ release, chart, version, repo string }{
		{auditLoki, "loki", "21.2.1", "grafana-community"},
		{auditCollector, "opentelemetry-collector", "0.178.3", "open-telemetry"},
	} {
		hr := rendered(t, auditDir, "HelmRelease", c.release)
		if ns := str(hr, "metadata", "namespace"); ns != monitoringNS {
			t.Errorf("HelmRelease %s: namespace %q", c.release, ns)
		}
		for p, want := range map[string]string{
			"spec.chart.spec.chart":          c.chart,
			"spec.chart.spec.version":        c.version,
			"spec.chart.spec.sourceRef.name": c.repo,
		} {
			if got := str(hr, strings.Split(p, ".")...); got != want {
				t.Errorf("HelmRelease %s: %s = %q, want %q", c.release, p, got, want)
			}
		}
	}
	col := rendered(t, auditDir, "HelmRelease", auditCollector)
	if img := str(col, "spec", "values", "image", "repository") + ":" + str(col, "spec", "values", "image", "tag"); img != "otel/opentelemetry-collector-contrib:0.163.2" {
		t.Errorf("collector image %q", img)
	}
	if v := str(col, "spec", "values", "configMap", "existingName"); v != auditConfigMap {
		t.Errorf("collector configMap.existingName %q, want %s", v, auditConfigMap)
	}
	repos := map[string]string{}
	for _, obj := range renderKustomization(t, auditDir) {
		if obj["kind"] == "HelmRepository" {
			repos[str(obj, "metadata", "name")] = str(obj, "spec", "url")
		}
	}
	doc := versionsDoc(t)
	for name, url := range map[string]string{
		"grafana-community": "https://grafana-community.github.io/helm-charts",
		"open-telemetry":    "https://open-telemetry.github.io/opentelemetry-helm-charts",
	} {
		if repos[name] != url {
			t.Errorf("HelmRepository %s: url %q, want %s", name, repos[name], url)
		}
		if !strings.Contains(doc, url) {
			t.Errorf("VERSIONS.md does not list %s", url)
		}
	}
	for _, want := range []string{"`21.2.1`", "`0.178.3`", "docker.io/grafana/loki:3.7.9", "otel/opentelemetry-collector-contrib:0.163.2"} {
		if !strings.Contains(doc, want) {
			t.Errorf("VERSIONS.md does not mention %s", want)
		}
	}
}

// TestAudit_collectorReceiverLimits checks the receiver limits: a write
// timeout shorter than the export to Loki makes LiteLLM retry entries already
// written (duplicates), and a body limit below a LiteLLM batch (up to 512
// entries) makes the collector refuse it (lost entries).
func TestAudit_collectorReceiverLimits(t *testing.T) {
	r, _ := lookup(auditRelay(t), "receivers", "webhook_event")
	m, _ := r.(map[string]any)
	for _, k := range []string{"read_timeout", "write_timeout"} {
		if m[k] != "10s" {
			t.Errorf("webhook_event %s = %v, want 10s (default 500ms)", k, m[k])
		}
	}
	if n, _ := m["max_request_body_size"].(float64); n < 8<<20 {
		t.Errorf("webhook_event max_request_body_size = %v, want at least 8 MiB (default 100 KiB)", m["max_request_body_size"])
	}
}
