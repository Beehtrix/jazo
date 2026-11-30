// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/secrets"
)

// profiles are the cluster directories of platform-core. Both declare the
// same Flux Kustomizations with the same graph; only paths and patches differ.
var profiles = []string{"platform-core/clusters/local/", "platform-core/clusters/cloud/"}

// wantLayering is the dependency graph of the Flux Kustomizations common to
// every profile: name -> dependsOn names (sorted).
var wantLayering = map[string][]string{
	"infra-controllers":  nil,
	"infra-configs":      {"infra-controllers"},
	"platform-data":      {"infra-configs"},
	"platform-apps":      {"platform-data"},
	"monitoring-configs": {"platform-apps"},
	"product-crds":       {"infra-controllers"},
	"product-operator":   {"platform-apps", "product-crds"},
	"product-api":        {"product-operator"},
	"models":             {"product-operator"},
	"keycloak-clients":   {"platform-apps"},
	"chat":               {"platform-data", "product-operator"},
	"gpu-metrics":        {"platform-apps"},
}

// cloudOnlyLayering are the Flux Kustomizations of the cloud profile alone:
// KAI Scheduler needs a GPU cluster (clusters/cloud/kai.yaml). The local profile
// declares none of them.
var cloudOnlyLayering = map[string][]string{
	"kai":         {"platform-apps"},
	"kai-configs": {"kai"},
}

// profileLayering returns the dependency graph expected of the profile
// directory dir: the common graph, plus the cloud-only Kustomizations for cloud.
func profileLayering(dir string) map[string][]string {
	want := map[string][]string{}
	for n, d := range wantLayering {
		want[n] = d
	}
	if dir == profiles[1] {
		for n, d := range cloudOnlyLayering {
			want[n] = d
		}
	}
	return want
}

// fluxKustomizations returns the Flux Kustomizations of the profile directory
// dir by name.
func fluxKustomizations(t *testing.T, dir string) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, d := range loadDocs(t) {
		if !strings.HasPrefix(d.file, dir) || d.obj["kind"] != "Kustomization" ||
			d.obj["apiVersion"] != "kustomize.toolkit.fluxcd.io/v1" {
			continue
		}
		name, _ := lookup(d.obj, "metadata", "name")
		s, _ := name.(string)
		if _, dup := out[s]; dup {
			t.Errorf("Flux Kustomization %q declared twice", s)
		}
		out[s] = d.obj
	}
	return out
}

func TestLayering_dependencyGraph(t *testing.T) {
	for _, dir := range profiles {
		testDependencyGraph(t, dir)
	}
}

func testDependencyGraph(t *testing.T, dir string) {
	ks := fluxKustomizations(t, dir)
	got := map[string][]string{}
	for name, obj := range ks {
		v, _ := lookup(obj, "spec", "dependsOn")
		list, _ := v.([]any)
		var deps []string
		for _, e := range list {
			m, _ := e.(map[string]any)
			n, _ := m["name"].(string)
			deps = append(deps, n)
		}
		sort.Strings(deps)
		got[name] = deps
	}
	if want := profileLayering(dir); !reflect.DeepEqual(got, want) {
		t.Errorf("Flux Kustomizations of %s:\n got  %v\n want %v", dir, got, want)
	}
}

func TestLayering_waitAndSubstitution(t *testing.T) {
	for _, dir := range profiles {
		testWaitAndSubstitution(t, dir)
	}
}

func testWaitAndSubstitution(t *testing.T, dir string) {
	for name, obj := range fluxKustomizations(t, dir) {
		if w, _ := lookup(obj, "spec", "wait"); w != true {
			t.Errorf("%s: Kustomization %s: spec.wait = %v, want true", dir, name, w)
		}
		v, _ := lookup(obj, "spec", "postBuild", "substituteFrom")
		list, _ := v.([]any)
		found := false
		for _, e := range list {
			m, _ := e.(map[string]any)
			if m["kind"] == "ConfigMap" && m["name"] == "jazo-cluster-vars" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: Kustomization %s: postBuild.substituteFrom lacks ConfigMap jazo-cluster-vars", dir, name)
		}
	}
}

// TestLayering_operatorBeforeModels checks that models waits, transitively,
// for the operator that renders them.
func TestLayering_operatorBeforeModels(t *testing.T) {
	for _, dir := range profiles {
		testOperatorBeforeModels(t, dir)
	}
}

func testOperatorBeforeModels(t *testing.T, dir string) {
	ks := fluxKustomizations(t, dir)
	seen := map[string]bool{}
	var walk func(string)
	walk = func(n string) {
		if seen[n] {
			return
		}
		seen[n] = true
		v, _ := lookup(ks[n], "spec", "dependsOn")
		list, _ := v.([]any)
		for _, e := range list {
			m, _ := e.(map[string]any)
			s, _ := m["name"].(string)
			walk(s)
		}
	}
	walk("models")
	for _, want := range []string{"product-operator", "product-crds", "platform-apps"} {
		if !seen[want] {
			t.Errorf("%s: models does not depend on %s", dir, want)
		}
	}
}

func TestLayering_rootListsEveryFile(t *testing.T) {
	for _, dir := range profiles {
		testRootListsEveryFile(t, dir)
	}
}

func testRootListsEveryFile(t *testing.T, dir string) {
	var resources []string
	for _, d := range loadDocs(t) {
		if d.file == dir+"kustomization.yaml" {
			v, _ := lookup(d.obj, "resources")
			list, _ := v.([]any)
			for _, r := range list {
				s, _ := r.(string)
				resources = append(resources, s)
			}
		}
	}
	files := map[string]bool{}
	for _, d := range loadDocs(t) {
		if strings.HasPrefix(d.file, dir) && d.file != dir+"kustomization.yaml" {
			files[strings.TrimPrefix(d.file, dir)] = true
		}
	}
	for f := range files {
		if !slices.Contains(resources, f) {
			t.Errorf("%skustomization.yaml does not list %s", dir, f)
		}
	}
	if len(files) == 0 {
		t.Errorf("%s: no Flux Kustomization file", dir)
	}
}

// TestLayering_profilesDifferOnlyInPathsAndPatches checks that the cloud
// Kustomizations are the local ones (wait, timeout, healthCheckExprs, source,
// substitution) except for spec.path and spec.patches.
func TestLayering_profilesDifferOnlyInPathsAndPatches(t *testing.T) {
	local := fluxKustomizations(t, profiles[0])
	cloud := fluxKustomizations(t, profiles[1])
	// The local e2e depends on the fake exporter: pin its path too.
	if ls, _ := local["gpu-metrics"]["spec"].(map[string]any); ls["path"] != "./components/fake-dcgm" {
		t.Errorf("local gpu-metrics: spec.path = %v, want ./components/fake-dcgm", ls["path"])
	}
	wantPaths := map[string]string{
		"infra-configs": cloudPathPrefix + "${JAZO_TLS_MODE}",
		"models":        "./models/cloud",
		// DCGM exporter on cloud, fake exporter on local (clusters/*/gpu-metrics.yaml).
		"gpu-metrics": "./components/dcgm",
	}
	for name := range cloud {
		if _, ok := local[name]; !ok && cloudOnlyLayering[name] == nil {
			t.Errorf("cloud declares Kustomization %s that local lacks and that is not in cloudOnlyLayering", name)
		}
	}
	for name, l := range local {
		c, ok := cloud[name]
		if !ok {
			t.Errorf("cloud lacks Kustomization %s", name)
			continue
		}
		ls, _ := l["spec"].(map[string]any)
		cs, _ := c["spec"].(map[string]any)
		want := ls["path"]
		if p, ok := wantPaths[name]; ok {
			want = p
		}
		if cs["path"] != want {
			t.Errorf("cloud %s: spec.path = %v, want %v", name, cs["path"], want)
		}
		strip := func(m map[string]any) map[string]any {
			out := map[string]any{}
			for k, v := range m {
				if k != "path" && k != "patches" {
					out[k] = v
				}
			}
			return out
		}
		if !reflect.DeepEqual(strip(ls), strip(cs)) {
			t.Errorf("cloud %s: spec differs from local beyond path and patches:\n local %v\n cloud %v", name, strip(ls), strip(cs))
		}
	}
}

// TestLayering_tlsModePathResolves checks that the infra-configs path of the
// cloud profile, substituted by jazo-root with every JAZO_TLS_MODE value
// (default from secrets.Vars included), names a kustomization directory.
func TestLayering_tlsModePathResolves(t *testing.T) {
	def := secrets.Vars(config.Default(config.ProfileCloud), "r/jazo/operator:test", "r/jazo/api:test")["JAZO_TLS_MODE"]
	if !slices.Contains(tlsModes, def) {
		t.Errorf("default JAZO_TLS_MODE %q is not one of %v", def, tlsModes)
	}
	for _, mode := range tlsModes {
		p := strings.Replace(cloudPathPrefix+"${JAZO_TLS_MODE}", "${JAZO_TLS_MODE}", mode, 1)
		readEmbedded(t, "platform-core/"+strings.TrimPrefix(p, "./")+"/kustomization.yaml")
	}
}

// TestLayering_infraConfigsWaitsForCertificates checks that infra-configs is
// Ready only once its Certificates are: kstatus ignores the Ready condition of
// a cert-manager Certificate, so platform-data would otherwise start before
// HTTPS works.
func TestLayering_infraConfigsWaitsForCertificates(t *testing.T) {
	for _, dir := range profiles {
		k := fluxKustomizations(t, dir)["infra-configs"]
		found := false
		for _, h := range list(k, "spec", "healthCheckExprs") {
			if str(h, "apiVersion") == "cert-manager.io/v1" && str(h, "kind") == "Certificate" &&
				strings.Contains(str(h, "current"), "c.type == 'Ready' && c.status == 'True'") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: infra-configs has no healthCheckExprs on the Ready condition of cert-manager.io/v1 Certificate", dir)
		}
	}
}
