// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	platform "jazo.ai/platform"
)

const (
	dashboardsDir = "platform-core/components/monitoring/dashboards/"
	// expectDataFile lists the panels that return data on the local e2e
	// cluster (test/e2e, step g2_dashboards).
	expectDataFile = dashboardsDir + "expect-data-local.txt"
)

// dashboardTitles are the six views of spec §5.7, by file name; their uid
// is jazo-<file name>, framed by the console (J3c, console_dashboards_test.go
// checks console/src/features/dashboards/views.ts against these files).
var dashboardTitles = map[string]string{
	"gpu-capacity":     "Capacité GPU",
	"costs":            "Coûts (FinOps)",
	"models":           "Modèles",
	"usage":            "Usage métier",
	"compliance-audit": "Conformité et audit",
	"platform-health":  "Santé plateforme",
}

// datasourceTypes are the only datasources a view may name, by uid.
var datasourceTypes = map[string]string{"prometheus": "prometheus", "jazo-loki": "loki"}

// grafanaPods are the pod labels of the Grafana Deployment of
// kube-prometheus-stack 92.22.0 (helm template), admitted on the Loki API.
var grafanaPods = map[string]any{
	"app.kubernetes.io/name":     "grafana",
	"app.kubernetes.io/instance": "kube-prometheus-stack",
}

// contractSeries are the recorded series the views may read (ADR 0010,
// §Décision 3); the intermediate series of rules-cost.yaml are not part of
// the contract.
var contractSeries = []string{
	"jazo:cost:gpu_hour", "jazo:cost:api_reference_per_mtok", "jazo:gpu_allocated:tenant",
	"jazo:cost_per_hour:tenant", "jazo:cost_per_hour:model", "jazo:tokens:tenant:rate1h",
}

var (
	recordedSeriesRe = regexp.MustCompile(`jazo:[a-z0-9_:]+`)
	// operatorGaugeRe finds the gauges of the operator; dedupedGaugeRe the
	// same gauges read through max by (...) (...), which counts an object
	// scraped from two operator pods once.
	operatorGaugeRe = regexp.MustCompile(`\bjazo_(?:modeldeployment|tenant)_[a-z_]+`)
	dedupedGaugeRe  = regexp.MustCompile(`max by \([a-z_, ]+\) \(\s*jazo_(?:modeldeployment|tenant)_[a-z_]+`)
	// constantFallbackRe finds a constant answered without any series.
	constantFallbackRe = regexp.MustCompile(`or\s+on\s*\(\s*\)\s*vector\(`)
)

// grafanaPanel is a panel of a view, with the fields the policy reads.
type grafanaPanel struct {
	ID         int             `json:"id"`
	Type       string          `json:"type"`
	Title      string          `json:"title"`
	Datasource json.RawMessage `json:"datasource"`
	Targets    []struct {
		RefID      string          `json:"refId"`
		Datasource json.RawMessage `json:"datasource"`
		Expr       string          `json:"expr"`
	} `json:"targets"`
	Panels []grafanaPanel `json:"panels"`
}

type grafanaDashboard struct {
	UID        string         `json:"uid"`
	Title      string         `json:"title"`
	Panels     []grafanaPanel `json:"panels"`
	Templating struct {
		List []struct {
			Name       string          `json:"name"`
			Datasource json.RawMessage `json:"datasource"`
		} `json:"list"`
	} `json:"templating"`
}

// flatPanels returns the panels of d, those of rows included.
func flatPanels(ps []grafanaPanel) []grafanaPanel {
	var out []grafanaPanel
	for _, p := range ps {
		out = append(out, p)
		out = append(out, flatPanels(p.Panels)...)
	}
	return out
}

// loadDashboard decodes the view file (without .json) of dashboardsDir.
func loadDashboard(t *testing.T, file string) (grafanaDashboard, []byte) {
	t.Helper()
	raw := readEmbedded(t, dashboardsDir+file+".json")
	var d grafanaDashboard
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("%s.json: invalid JSON: %v", file, err)
	}
	return d, raw
}

// checkDatasource checks that ref names a datasource by uid among
// datasourceTypes, with its type; an empty ref (text panel) is allowed.
func checkDatasource(t *testing.T, where string, ref json.RawMessage) {
	t.Helper()
	if len(ref) == 0 || string(ref) == "null" {
		return
	}
	var ds struct {
		Type string `json:"type"`
		UID  string `json:"uid"`
	}
	if err := json.Unmarshal(ref, &ds); err != nil {
		t.Errorf("%s: datasource %s is not a {type, uid} reference", where, ref)
		return
	}
	if want, ok := datasourceTypes[ds.UID]; !ok || ds.Type != want {
		t.Errorf("%s: datasource %s, want uid prometheus (type prometheus) or jazo-loki (type loki)", where, ref)
	}
}

// TestDashboards_sixViews checks each view file: valid JSON, uid jazo-<file>,
// expected title, datasources by uid prometheus or jazo-loki only (no
// ${DS_...} variable, no __inputs), a title on every panel, no duplicate
// panel id, and no other JSON file in the directory.
func TestDashboards_sixViews(t *testing.T) {
	entries, err := fs.ReadDir(platform.PlatformCore, strings.TrimSuffix(dashboardsDir, "/"))
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		if path.Ext(e.Name()) == ".json" {
			files = append(files, strings.TrimSuffix(e.Name(), ".json"))
		}
	}
	var want []string
	for f := range dashboardTitles {
		want = append(want, f)
	}
	slices.Sort(files)
	slices.Sort(want)
	if !slices.Equal(files, want) {
		t.Fatalf("%s: views %v, want %v", dashboardsDir, files, want)
	}
	uids := map[string]string{}
	for _, f := range files {
		d, raw := loadDashboard(t, f)
		if d.UID != "jazo-"+f {
			t.Errorf("%s.json: uid %q, want %q", f, d.UID, "jazo-"+f)
		}
		if prev, ok := uids[d.UID]; ok {
			t.Errorf("%s.json: uid %q already used by %s", f, d.UID, prev)
		}
		uids[d.UID] = f
		if d.Title != dashboardTitles[f] {
			t.Errorf("%s.json: title %q, want %q", f, d.Title, dashboardTitles[f])
		}
		for _, bad := range []string{"${DS_", "__inputs", "__requires"} {
			if strings.Contains(string(raw), bad) {
				t.Errorf("%s.json: contains %q (exported dashboard with datasource inputs)", f, bad)
			}
		}
		for _, v := range d.Templating.List {
			checkDatasource(t, f+".json: variable "+v.Name, v.Datasource)
		}
		panels := flatPanels(d.Panels)
		if len(panels) == 0 {
			t.Errorf("%s.json: no panel", f)
		}
		ids := map[int]string{}
		for _, p := range panels {
			where := f + ".json: panel " + p.Title
			if strings.TrimSpace(p.Title) == "" {
				t.Errorf("%s.json: panel id %d has no title", f, p.ID)
			}
			if prev, ok := ids[p.ID]; ok {
				t.Errorf("%s.json: panel id %d used by %q and %q", f, p.ID, prev, p.Title)
			}
			ids[p.ID] = p.Title
			checkDatasource(t, where, p.Datasource)
			if p.Type != "text" && p.Type != "row" && len(p.Targets) == 0 {
				t.Errorf("%s: no query", where)
			}
			refs := map[string]bool{}
			for _, tg := range p.Targets {
				checkDatasource(t, where+" "+tg.RefID, tg.Datasource)
				if refs[tg.RefID] {
					t.Errorf("%s: refId %q used twice", where, tg.RefID)
				}
				refs[tg.RefID] = true
				if strings.TrimSpace(tg.Expr) == "" {
					t.Errorf("%s %s: empty query", where, tg.RefID)
				}
			}
		}
	}
}

// TestDashboards_contractSeries checks that the queries read the series of
// the contract only (no intermediate recorded series of rules-cost.yaml)
// and every operator gauge through max by the labels of its object.
func TestDashboards_contractSeries(t *testing.T) {
	for f := range dashboardTitles {
		d, _ := loadDashboard(t, f)
		for _, p := range flatPanels(d.Panels) {
			for _, tg := range p.Targets {
				where := f + ".json: panel " + p.Title + " " + tg.RefID
				for _, s := range recordedSeriesRe.FindAllString(tg.Expr, -1) {
					if !slices.Contains(contractSeries, s) {
						t.Errorf("%s: reads %s, not a series of the contract %v", where, s, contractSeries)
					}
				}
				if all, deduped := len(operatorGaugeRe.FindAllString(tg.Expr, -1)), len(dedupedGaugeRe.FindAllString(tg.Expr, -1)); all != deduped {
					t.Errorf("%s: %d operator gauge(s) read without max by (...) first: %s", where, all-deduped, tg.Expr)
				}
			}
		}
	}
}

// TestDashboards_expectDataLocal checks the panel list of the local e2e:
// each line names exactly one panel of the six views, every view has at
// least three listed panels other than text and KAI panels, and no listed
// panel answers a constant when its source is missing (or on () vector(0)):
// its data must prove that the series exist.
func TestDashboards_expectDataLocal(t *testing.T) {
	byTitle := map[string][]string{}
	types := map[string]string{}
	exprs := map[string][]string{}
	for f := range dashboardTitles {
		d, _ := loadDashboard(t, f)
		for _, p := range flatPanels(d.Panels) {
			byTitle[p.Title] = append(byTitle[p.Title], f)
			types[p.Title] = p.Type
			for _, tg := range p.Targets {
				exprs[p.Title] = append(exprs[p.Title], tg.Expr)
			}
		}
	}
	perView := map[string]int{}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(readEmbedded(t, expectDataFile)), "\n") {
		title := strings.TrimSpace(line)
		if title == "" {
			continue
		}
		if seen[title] {
			t.Errorf("%s: %q listed twice", expectDataFile, title)
		}
		seen[title] = true
		views := byTitle[title]
		if len(views) != 1 {
			t.Errorf("%s: %q names %d panels of the views %v, want exactly one", expectDataFile, title, len(views), views)
			continue
		}
		if types[title] == "text" || strings.Contains(title, "KAI") {
			t.Errorf("%s: %q is a text or KAI panel: it has no data on the local profile", expectDataFile, title)
			continue
		}
		for _, e := range exprs[title] {
			if constantFallbackRe.MatchString(e) {
				t.Errorf("%s: %q answers a constant without its source (%s): it proves no data", expectDataFile, title, e)
			}
		}
		perView[views[0]]++
	}
	for f := range dashboardTitles {
		if perView[f] < 3 {
			t.Errorf("%s: %d panels of %s.json, want at least 3", expectDataFile, perView[f], f)
		}
	}
}

// TestDashboards_configMaps checks the generator of the views: one ConfigMap
// per view in jazo-monitoring, without hash suffix, labelled for the Grafana
// sidecar, in the folder JAZO, with Flux substitution disabled; and the
// Kustomization monitoring-configs applies them.
func TestDashboards_configMaps(t *testing.T) {
	var k map[string]any
	if err := yaml.Unmarshal(readEmbedded(t, dashboardsDir+"kustomization.yaml"), &k); err != nil {
		t.Fatal(err)
	}
	if ns := str(k, "namespace"); ns != monitoringNS {
		t.Errorf("dashboards: namespace %q, want %s", ns, monitoringNS)
	}
	if v, _ := lookup(k, "generatorOptions", "disableNameSuffixHash"); v != true {
		t.Errorf("dashboards: generatorOptions.disableNameSuffixHash %v, want true", v)
	}
	if v := str(k, "generatorOptions", "labels", "grafana_dashboard"); v != "1" {
		t.Errorf("dashboards: generated label grafana_dashboard %q, want \"1\" (sidecar label of kube-prometheus-stack)", v)
	}
	for key, want := range map[string]string{
		"kustomize.toolkit.fluxcd.io/substitute": "disabled",
		"grafana_folder":                         "JAZO",
	} {
		if v := str(k, "generatorOptions", "annotations", key); v != want {
			t.Errorf("dashboards: generated annotation %s %q, want %q", key, v, want)
		}
	}
	var files []string
	for _, g := range list(k, "configMapGenerator") {
		fs := strs(g, "files")
		if len(fs) != 1 {
			t.Errorf("dashboards: ConfigMap %s holds %v, want one view", str(g, "name"), fs)
			continue
		}
		view := strings.TrimSuffix(fs[0], ".json")
		if str(g, "name") != "jazo-dashboard-"+view {
			t.Errorf("dashboards: ConfigMap %q for %s, want jazo-dashboard-%s", str(g, "name"), fs[0], view)
		}
		for _, field := range []string{"namespace", "options", "behavior"} {
			if _, ok := g[field]; ok {
				t.Errorf("dashboards: ConfigMap %s sets %s, which would override generatorOptions", str(g, "name"), field)
			}
		}
		files = append(files, view)
	}
	var want []string
	for f := range dashboardTitles {
		want = append(want, f)
	}
	slices.Sort(files)
	slices.Sort(want)
	if !slices.Equal(files, want) {
		t.Errorf("dashboards: ConfigMaps of %v, want one per view %v", files, want)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(readEmbedded(t, "platform-core/components/monitoring/configs/kustomization.yaml"), &cfg); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strs(cfg, "resources"), "../dashboards") {
		t.Errorf("components/monitoring/configs/kustomization.yaml does not apply ../dashboards")
	}
	// The sidecar puts the views in the folder named by the annotation.
	kps := rendered(t, "platform-core/components/", "HelmRelease", "kube-prometheus-stack")
	if v := str(kps, "spec", "values", "grafana", "sidecar", "dashboards", "folderAnnotation"); v != "grafana_folder" {
		t.Errorf("kube-prometheus-stack: grafana.sidecar.dashboards.folderAnnotation %q, want grafana_folder", v)
	}
	if v, _ := lookup(kps, "spec", "values", "grafana", "sidecar", "dashboards", "provider", "foldersFromFilesStructure"); v != true {
		t.Errorf("kube-prometheus-stack: grafana.sidecar.dashboards.provider.foldersFromFilesStructure %v, want true", v)
	}
}

// TestGrafana_datasources checks the datasource jazo-loki: the Loki of the
// audit journal, read-only in Grafana; the Prometheus datasource of the
// chart keeps its uid prometheus (no override).
func TestGrafana_datasources(t *testing.T) {
	kps := rendered(t, "platform-core/components/", "HelmRelease", "kube-prometheus-stack")
	ds := list(kps, "spec", "values", "grafana", "additionalDataSources")
	if len(ds) != 1 {
		t.Fatalf("kube-prometheus-stack: %d additional datasources, want 1 (jazo-loki)", len(ds))
	}
	want := map[string]any{"uid": "jazo-loki", "type": "loki", "access": "proxy",
		"url": "http://jazo-audit-loki.jazo-monitoring.svc:3100", "editable": false}
	for k, v := range want {
		if !reflect.DeepEqual(ds[0][k], v) {
			t.Errorf("datasource jazo-loki: %s = %v, want %v", k, ds[0][k], v)
		}
	}
	if v, ok := lookup(kps, "spec", "values", "grafana", "sidecar", "datasources", "uid"); ok && v != "prometheus" {
		t.Errorf("kube-prometheus-stack: grafana.sidecar.datasources.uid %v, want the chart default prometheus", v)
	}
	// The pod labels the Loki NetworkPolicy admits are those of the chart's
	// Grafana: no rename of the release or of the sub-chart.
	for _, p := range [][]string{{"spec", "releaseName"}, {"spec", "targetNamespace"},
		{"spec", "values", "grafana", "nameOverride"}, {"spec", "values", "grafana", "fullnameOverride"}} {
		if v, ok := lookup(kps, p...); ok {
			t.Errorf("kube-prometheus-stack: %s = %v changes the Grafana pod labels %v", strings.Join(p, "."), v, grafanaPods)
		}
	}
}

// TestGrafana_platformAdminsOnly checks that only members of the Keycloak
// group platform-admins open a Grafana session (spec §5.7, D15): the role
// path gives the role Viewer to the group and to nobody else (no fallback
// role; the local grafana-admin account is the only administrator), the
// strict mapping refuses a login without role, and neither anonymous access
// nor the sign-up form is open.
func TestGrafana_platformAdminsOnly(t *testing.T) {
	for _, p := range grafanaLoginProblems(grafanaIni(t)) {
		t.Error(p)
	}
}

// grafanaIni returns the lookup of a key of grafana.ini in the values of the
// HelmRelease kube-prometheus-stack.
func grafanaIni(t *testing.T) func(keys ...string) (any, bool) {
	t.Helper()
	kps := rendered(t, "platform-core/components/", "HelmRelease", "kube-prometheus-stack")
	return func(keys ...string) (any, bool) {
		return lookup(kps, append([]string{"spec", "values", "grafana", "grafana.ini"}, keys...)...)
	}
}

// grafanaLoginProblems lists what lets someone outside platform-admins, or
// with a role above Viewer, open a Grafana session (shared with the checks
// of the embedding in the console, console_dashboards_test.go).
func grafanaLoginProblems(ini func(keys ...string) (any, bool)) []string {
	var out []string
	path, _ := ini("auth.generic_oauth", "role_attribute_path")
	p, _ := path.(string)
	if !strings.Contains(p, "'platform-admins'") {
		out = append(out, fmt.Sprintf("role_attribute_path %q does not test the group platform-admins", p))
	}
	if strings.Contains(p, "||") {
		out = append(out, fmt.Sprintf("role_attribute_path %q has a fallback (||): every realm user would get a role", p))
	}
	// Viewer keeps the views, without datasource nor contact point
	// management: an Admin could create a second datasource pointing at Loki,
	// an Editor a webhook contact point, both sent from the Grafana pod that
	// the Loki NetworkPolicy admits (push or erase around the collector).
	// JMESPath literals may also be written "..." or `...`: only single
	// quotes are accepted, so that every literal is seen below.
	if strings.ContainsAny(p, "\"`") {
		out = append(out, fmt.Sprintf("role_attribute_path %q has a double-quoted or backtick literal: write roles in single quotes", p))
	}
	roles := 0
	for _, role := range regexp.MustCompile(`'([^']*)'`).FindAllStringSubmatch(p, -1) {
		if role[1] == "platform-admins" {
			continue
		}
		roles++
		if role[1] != "Viewer" {
			out = append(out, fmt.Sprintf("role_attribute_path %q returns the role %q, want Viewer only (never Editor, Admin nor GrafanaAdmin)", p, role[1]))
		}
	}
	if roles == 0 {
		out = append(out, fmt.Sprintf("role_attribute_path %q returns no role, want Viewer", p))
	}
	if v, _ := ini("auth.generic_oauth", "role_attribute_strict"); v != true {
		out = append(out, fmt.Sprintf("auth.generic_oauth.role_attribute_strict %v, want true (a login without role is refused)", v))
	}
	if v, ok := ini("auth.generic_oauth", "skip_org_role_sync"); ok && v != false {
		out = append(out, fmt.Sprintf("auth.generic_oauth.skip_org_role_sync %v: the role would not be evaluated at login", v))
	}
	if v, _ := ini("auth.anonymous", "enabled"); v != false {
		out = append(out, fmt.Sprintf("auth.anonymous.enabled %v, want false", v))
	}
	if v, _ := ini("users", "allow_sign_up"); v != false {
		out = append(out, fmt.Sprintf("users.allow_sign_up %v, want false", v))
	}
	// Org mapping grants org roles beside role_attribute_path.
	for _, k := range []string{"org_mapping", "org_attribute_path"} {
		if v, ok := ini("auth.generic_oauth", k); ok {
			out = append(out, fmt.Sprintf("auth.generic_oauth.%s = %v: a second way to grant a Grafana role", k, v))
		}
	}
	for _, k := range []string{"auto_assign_org_role", "auto_assign_org"} {
		if v, ok := ini("users", k); ok {
			out = append(out, fmt.Sprintf("users.%s = %v: no default role for a user outside platform-admins", k, v))
		}
	}
	return out
}

// TestDashboards_costIntervalPinned checks that the group jazo-cost is
// evaluated every minute: the views turn its hourly series into amounts with
// sum_over_time(...)/60 and its token rates into tokens with *60, which hold
// for one sample per minute only (costs.json).
func TestDashboards_costIntervalPinned(t *testing.T) {
	var pr map[string]any
	if err := yaml.Unmarshal(readEmbedded(t, "platform-core/components/monitoring/configs/rules-cost.yaml"), &pr); err != nil {
		t.Fatal(err)
	}
	groups := list(pr, "spec", "groups")
	if len(groups) != 1 || str(groups[0], "name") != "jazo-cost" || str(groups[0], "interval") != "1m" {
		t.Fatalf("rules-cost.yaml: groups %v, want the single group jazo-cost with interval 1m (the cost views divide by 60)", groups)
	}
	if _, raw := loadDashboard(t, "costs"); !strings.Contains(string(raw), "/ 60") {
		t.Errorf("costs.json no longer divides by 60: update this test with the views")
	}
}

// personalDataLabels are the LiteLLM metric labels that name a person or a
// caller (v1.108.2, UserAPIKeyLabelNames): never stored in Prometheus.
var personalDataLabels = []string{"end_user", "user", "user_email", "user_alias", "client_ip", "user_agent"}

// TestLiteLLM_noPersonalDataLabels checks that LiteLLM drops the labels of
// personalDataLabels from every metric (prometheus_exclude_labels, read when
// the prometheus logger is created: listed before callbacks), that it keeps
// the labels the cost rules and the views read, and that no view or rule
// reads a dropped label.
func TestLiteLLM_noPersonalDataLabels(t *testing.T) {
	cm := rendered(t, litellmConfigDir, "ConfigMap", "litellm-proxy-config")
	values := str(cm, "data", "values.yaml")
	settings, _ := litellmProxyConfig(t)["litellm_settings"].(map[string]any)
	var excluded []string
	if l, ok := settings["prometheus_exclude_labels"].([]any); ok {
		for _, v := range l {
			s, _ := v.(string)
			excluded = append(excluded, s)
		}
	}
	for _, l := range personalDataLabels {
		if !slices.Contains(excluded, l) {
			t.Errorf("litellm_settings.prometheus_exclude_labels %v lacks %s", excluded, l)
		}
	}
	for _, keep := range []string{"team", "model_id", "api_key_alias", "requested_model", "model_group"} {
		if slices.Contains(excluded, keep) {
			t.Errorf("litellm_settings.prometheus_exclude_labels drops %s, read by the cost rules or the views", keep)
		}
	}
	key := func(k string) int {
		if m := regexp.MustCompile(`(?m)^\s+` + k + `:`).FindStringIndex(values); m != nil {
			return m[0]
		}
		return -1
	}
	if ex, cb := key("prometheus_exclude_labels"), key("callbacks"); ex < 0 || cb < 0 || ex > cb {
		t.Errorf("litellm_settings: prometheus_exclude_labels must come before callbacks (the prometheus logger reads it when it is created)")
	}
	// No view or rule reads a dropped label.
	labelRe := regexp.MustCompile(`\b(` + strings.Join(personalDataLabels, "|") + `)\b\s*(=|!=|=~|!~|,|\))`)
	for f := range dashboardTitles {
		d, _ := loadDashboard(t, f)
		for _, p := range flatPanels(d.Panels) {
			for _, tg := range p.Targets {
				if strings.Contains(tg.Expr, "litellm_") && labelRe.MatchString(tg.Expr) {
					t.Errorf("%s.json: panel %s reads a dropped LiteLLM label: %s", f, p.Title, tg.Expr)
				}
			}
		}
	}
	rules := 0
	for _, f := range []string{"rules-cost.yaml", "rules-alerts.yaml"} {
		var pr map[string]any
		if err := yaml.Unmarshal(readEmbedded(t, "platform-core/components/monitoring/configs/"+f), &pr); err != nil {
			t.Fatal(err)
		}
		for _, g := range list(pr, "spec", "groups") {
			for _, r := range list(g, "rules") {
				expr := str(r, "expr")
				rules++
				if strings.Contains(expr, "litellm_") && labelRe.MatchString(expr) {
					t.Errorf("%s: rule %s%s reads a dropped LiteLLM label: %s", f, str(r, "record"), str(r, "alert"), expr)
				}
			}
		}
	}
	if rules == 0 {
		t.Errorf("no rule read from rules-cost.yaml and rules-alerts.yaml: this test no longer checks them")
	}
}
