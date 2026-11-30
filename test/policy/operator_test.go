// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	platform "jazo.ai/platform"
	"jazo.ai/platform/internal/operator/tenant"
)

const simulatedGPUShareFlag = "--simulated-gpu-share"

// TestOperator_simulatedGPUShareLocalOnly checks that only the local profile
// counts a GPU share for models without GPU: the product-operator
// Kustomization of clusters/local patches --simulated-gpu-share=0.5 into the
// operator container, and no other file of platform-core names the option.
func TestOperator_simulatedGPUShareLocalOnly(t *testing.T) {
	err := fs.WalkDir(platform.PlatformCore, "platform-core", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, profiles[0]) {
			return err
		}
		data, err := fs.ReadFile(platform.PlatformCore, p)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), simulatedGPUShareFlag) {
			t.Errorf("%s names %s: only clusters/local may set it", p, simulatedGPUShareFlag)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var dep map[string]any
	for _, d := range docsOf(t, "platform-core/product/operator/", "Deployment") {
		if str(d.obj, "metadata", "name") == "jazo-operator" {
			dep = d.obj
		}
	}
	if dep == nil {
		t.Fatal("no Deployment jazo-operator under product/operator")
	}
	k, ok := fluxKustomizations(t, profiles[0])["product-operator"]
	if !ok {
		t.Fatal("local lacks Kustomization product-operator")
	}
	for _, p := range list(k, "spec", "patches") {
		if str(p, "target", "kind") == "Deployment" && str(p, "target", "name") == "jazo-operator" {
			dep = applyJSONPatch(t, dep, str(p, "patch"))
		}
	}
	for _, c := range list(dep, "spec", "template", "spec", "containers") {
		if str(c, "name") != "operator" {
			continue
		}
		if args := strs(c, "args"); !slices.Contains(args, simulatedGPUShareFlag+"=0.5") {
			t.Errorf("local operator args %v lack %s=0.5", args, simulatedGPUShareFlag)
		}
		return
	}
	t.Error("Deployment jazo-operator has no container operator")
}

// TestOperator_serviceMonitorHonorsLabels checks that Prometheus keeps the
// namespace label of the operator gauges (the namespace of a ModelDeployment)
// instead of renaming it exported_namespace in favour of the namespace of the
// scrape target (jazo-product).
func TestOperator_serviceMonitorHonorsLabels(t *testing.T) {
	for _, d := range docsOf(t, "platform-core/product/operator/", "ServiceMonitor") {
		if str(d.obj, "metadata", "name") != "jazo-operator" {
			continue
		}
		eps := list(d.obj, "spec", "endpoints")
		if len(eps) == 0 {
			t.Fatal("ServiceMonitor jazo-operator has no endpoint")
		}
		for _, ep := range eps {
			if ep["honorLabels"] != true {
				t.Errorf("ServiceMonitor jazo-operator endpoint %v: honorLabels must be true", ep["port"])
			}
		}
		return
	}
	t.Fatal("no ServiceMonitor jazo-operator under product/operator")
}

// The operator creates, in each tenant namespace, the Role that lets the API
// read the Secret of a key it just created (Task 6). Kubernetes lets it grant
// a right it holds itself (get on secrets, cluster-wide) without `escalate`;
// it may manage roles and rolebindings, and must hold neither `escalate`,
// `bind` nor anything on clusterroles.
func TestOperator_rbacCanGrantSecretsGet(t *testing.T) {
	cr := rendered(t, "platform-core/product/operator/", "ClusterRole", "jazo-operator")
	grantable := false
	// Per resource: the verbs held with no name restriction, and those held
	// on the names listed (the Role and RoleBinding of the Tenant reconciler).
	free := map[string][]string{}
	named := map[string][]string{}
	for _, r := range list(cr, "rules") {
		groups, resources, verbs := strs(r, "apiGroups"), strs(r, "resources"), strs(r, "verbs")
		names := strs(r, "resourceNames")
		if slices.Contains(resources, "*") || slices.Contains(verbs, "*") {
			t.Errorf("ClusterRole jazo-operator: wildcard in rule %v", r)
		}
		// A wildcard group matches the rbac group too.
		if slices.Contains(groups, "rbac.authorization.k8s.io") || slices.Contains(groups, "*") {
			for _, res := range resources {
				if len(names) == 0 {
					free[res] = append(free[res], verbs...)
				} else {
					named[res] = append(named[res], verbs...)
				}
			}
			for _, v := range verbs {
				if v == "escalate" || v == "bind" {
					t.Errorf("ClusterRole jazo-operator: verb %q on %v", v, resources)
				}
			}
			if len(names) > 0 && !slices.Equal(names, []string{tenant.APIKeysAccess}) {
				t.Errorf("rule %v: resourceNames %v, want only %s", r, names, tenant.APIKeysAccess)
			}
		}
		if slices.Contains(groups, "") && slices.Contains(resources, "secrets") && slices.Contains(verbs, "get") && len(names) == 0 {
			grantable = true
		}
	}
	if !grantable {
		t.Error("the operator does not hold get on secrets: it could not grant it")
	}
	// Closed lists: any other verb (deletecollection included) fails, with or
	// without a name.
	sorted := func(v []string) []string {
		v = slices.Clone(v)
		slices.Sort(v)
		return slices.Compact(v)
	}
	for _, res := range []string{"roles", "rolebindings"} {
		if got, want := sorted(free[res]), []string{"create", "get", "list", "watch"}; !slices.Equal(got, want) {
			t.Errorf("ClusterRole jazo-operator: verbs on %s without resourceNames = %v, want exactly %v", res, got, want)
		}
		if got, want := sorted(named[res]), []string{"delete", "patch", "update"}; !slices.Equal(got, want) {
			t.Errorf("ClusterRole jazo-operator: verbs on %s named %s = %v, want exactly %v", res, tenant.APIKeysAccess, got, want)
		}
	}
	for _, m := range []map[string][]string{free, named} {
		for res := range m {
			if res != "roles" && res != "rolebindings" {
				t.Errorf("ClusterRole jazo-operator has rights on rbac %s: only roles and rolebindings", res)
			}
		}
	}
	// The flag of the product.
	var dep map[string]any
	for _, d := range docsOf(t, "platform-core/product/operator/", "Deployment") {
		if str(d.obj, "metadata", "name") == "jazo-operator" {
			dep = d.obj
		}
	}
	if dep == nil {
		t.Fatal("no Deployment jazo-operator")
	}
	for _, c := range list(dep, "spec", "template", "spec", "containers") {
		if str(c, "name") == "operator" {
			if !slices.Contains(strs(c, "args"), "--api-service-account=jazo-console/jazo-api") {
				t.Errorf("operator args %v lack --api-service-account=jazo-console/jazo-api", strs(c, "args"))
			}
			return
		}
	}
	t.Error("Deployment jazo-operator has no container operator")
}
