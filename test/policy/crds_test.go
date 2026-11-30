// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"sigs.k8s.io/yaml"
)

const crdDir = "../../platform-core/product/crds"

var crdFiles = []string{"jazo.ai_tenants.yaml", "jazo.ai_apikeys.yaml", "jazo.ai_modeldeployments.yaml"}

// TestCRDsCommittedMatchTypes regenerates the CRDs into a temporary directory
// and compares them with the committed files.
func TestCRDsCommittedMatchTypes(t *testing.T) {
	out := t.TempDir()
	cmd := exec.Command("go", "tool", "controller-gen", "crd:crdVersions=v1", "paths=./api/...", "output:crd:artifacts:config="+out)
	cmd.Dir = "../.."
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("controller-gen: %v\n%s", err, b)
	}
	for _, f := range crdFiles {
		want, err := os.ReadFile(filepath.Join(out, f))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(crdDir, f))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(want, got) {
			t.Errorf("%s is stale: run `make manifests`", f)
		}
	}
}

// bound is the minimum of an integer schema property.
type bound struct {
	Minimum *float64 `json:"minimum"`
	Default any      `json:"default"`
}

// TestModelDeploymentCRDValidation checks the schema constraints that protect
// the operator: replica bounds and queue target >= 1, maxReplicas >=
// minReplicas, and unique aliases.
func TestModelDeploymentCRDValidation(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(crdDir, "jazo.ai_modeldeployments.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var crd struct {
		Spec struct {
			Versions []struct {
				Schema struct {
					OpenAPIV3Schema struct {
						Properties struct {
							Spec struct {
								Properties struct {
									Autoscaling struct {
										Properties struct {
											MinReplicas bound `json:"minReplicas"`
											MaxReplicas bound `json:"maxReplicas"`
											QueueTarget bound `json:"queueTarget"`
										} `json:"properties"`
										Validations []struct {
											Rule    string `json:"rule"`
											Message string `json:"message"`
										} `json:"x-kubernetes-validations"`
									} `json:"autoscaling"`
									Model struct {
										Pattern string `json:"pattern"`
									} `json:"model"`
									Aliases struct {
										MaxItems *int64 `json:"maxItems"`
										Items    struct {
											MaxLength *int64 `json:"maxLength"`
										} `json:"items"`
										Validations []struct {
											Rule    string `json:"rule"`
											Message string `json:"message"`
										} `json:"x-kubernetes-validations"`
									} `json:"aliases"`
								} `json:"properties"`
							} `json:"spec"`
						} `json:"properties"`
					} `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(data, &crd); err != nil {
		t.Fatal(err)
	}
	if len(crd.Spec.Versions) != 1 {
		t.Fatalf("want 1 version, got %d", len(crd.Spec.Versions))
	}
	props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties.Spec.Properties
	as := props.Autoscaling
	for name, b := range map[string]bound{
		"minReplicas": as.Properties.MinReplicas, "maxReplicas": as.Properties.MaxReplicas, "queueTarget": as.Properties.QueueTarget,
	} {
		if b.Minimum == nil || *b.Minimum != 1 {
			t.Errorf("%s minimum = %v, want 1", name, b.Minimum)
		}
	}
	if as.Properties.MaxReplicas.Default != nil {
		t.Errorf("maxReplicas default = %v, want none (ApplyDefaults sets it to minReplicas)", as.Properties.MaxReplicas.Default)
	}
	if len(as.Validations) != 1 || as.Validations[0].Rule != "!has(self.maxReplicas) || self.maxReplicas >= self.minReplicas" {
		t.Errorf("autoscaling must carry the maxReplicas >= minReplicas CEL rule, got %+v", as.Validations)
	}
	a := props.Aliases
	if a.MaxItems == nil || *a.MaxItems != 16 {
		t.Errorf("aliases maxItems = %v, want 16 (bounds the CEL cost)", a.MaxItems)
	}
	if a.Items.MaxLength == nil || *a.Items.MaxLength != 63 {
		t.Errorf("aliases item maxLength = %v, want 63 (bounds the CEL cost)", a.Items.MaxLength)
	}
	rules := map[string]string{}
	for _, v := range a.Validations {
		rules[v.Message] = v.Rule
	}
	if len(rules) != 2 || rules["aliases must be unique"] == "" ||
		rules["aliases must not contain '/'"] != "self.all(a, !a.contains('/'))" {
		t.Errorf("aliases must carry the uniqueness and no-slash CEL rules, got %+v", a.Validations)
	}
	if props.Model.Pattern != "^[A-Za-z0-9][A-Za-z0-9._-]*$" {
		t.Errorf("model pattern = %q, want ^[A-Za-z0-9][A-Za-z0-9._-]*$ (no '/')", props.Model.Pattern)
	}
}

// TestTenantCRDNameRules checks the Tenant name rules: the namespace
// tenant-<name> must be a valid DNS label (63 characters), so the name is
// at most 56 characters, without dots.
func TestTenantCRDNameRules(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(crdDir, "jazo.ai_tenants.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var crd struct {
		Spec struct {
			Versions []struct {
				Schema struct {
					OpenAPIV3Schema struct {
						Validations []struct {
							Rule    string `json:"rule"`
							Message string `json:"message"`
						} `json:"x-kubernetes-validations"`
					} `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(data, &crd); err != nil {
		t.Fatal(err)
	}
	if len(crd.Spec.Versions) != 1 {
		t.Fatalf("want 1 version, got %d", len(crd.Spec.Versions))
	}
	got := map[string]string{}
	for _, v := range crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Validations {
		got[v.Rule] = v.Message
	}
	for rule, msg := range map[string]string{
		"size(self.metadata.name) <= 56":                                "tenant name must be at most 56 characters",
		"self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')": "tenant name must be a DNS label: lowercase letters, digits and '-'",
	} {
		if got[rule] != msg {
			t.Errorf("Tenant CEL rule %q: message = %q, want %q (rules: %v)", rule, got[rule], msg, got)
		}
	}
}

// celRule is an x-kubernetes-validations entry.
type celRule struct {
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// exportField is a string property of an ApiKey exportTo entry.
type exportField struct {
	MaxLength   *int64    `json:"maxLength"`
	Validations []celRule `json:"x-kubernetes-validations"`
}

// TestApiKeyCRDExportRules checks the ApiKey spec.exportTo constraints: at
// most 4 targets, unique (namespace, name) pairs (list map keyed on both),
// namespaces DNS labels and names DNS subdomains (CEL, bounded lengths).
func TestApiKeyCRDExportRules(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(crdDir, "jazo.ai_apikeys.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var crd struct {
		Spec struct {
			Versions []struct {
				Schema struct {
					OpenAPIV3Schema struct {
						Properties struct {
							Spec struct {
								Properties struct {
									ExportTo struct {
										MaxItems *int64   `json:"maxItems"`
										ListType string   `json:"x-kubernetes-list-type"`
										MapKeys  []string `json:"x-kubernetes-list-map-keys"`
										Items    struct {
											Required   []string `json:"required"`
											Properties struct {
												Namespace exportField `json:"namespace"`
												Name      exportField `json:"name"`
											} `json:"properties"`
										} `json:"items"`
									} `json:"exportTo"`
								} `json:"properties"`
							} `json:"spec"`
						} `json:"properties"`
					} `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(data, &crd); err != nil {
		t.Fatal(err)
	}
	if len(crd.Spec.Versions) != 1 {
		t.Fatalf("want 1 version, got %d", len(crd.Spec.Versions))
	}
	e := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties.Spec.Properties.ExportTo
	if e.MaxItems == nil || *e.MaxItems != 4 {
		t.Errorf("exportTo maxItems = %v, want 4", e.MaxItems)
	}
	if e.ListType != "map" || len(e.MapKeys) != 2 || e.MapKeys[0] != "namespace" || e.MapKeys[1] != "name" {
		t.Errorf("exportTo list type %q keys %v, want a map keyed on namespace and name (unique pairs)", e.ListType, e.MapKeys)
	}
	if len(e.Items.Required) != 2 {
		t.Errorf("exportTo required = %v, want namespace and name", e.Items.Required)
	}
	for name, c := range map[string]struct {
		field     exportField
		maxLength int64
		rules     []string
	}{
		"namespace": {e.Items.Properties.Namespace, 63, []string{"self.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')"}},
		// -apikey is reserved for ApiKey Secrets: no squatting of another
		// tenant's future ApiKey Secret, no export onto its own Secret.
		"name": {e.Items.Properties.Name, 253, []string{
			"self.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$')",
			"!self.endsWith('-apikey')",
		}},
	} {
		if c.field.MaxLength == nil || *c.field.MaxLength != c.maxLength {
			t.Errorf("exportTo %s maxLength = %v, want %d (bounds the CEL cost)", name, c.field.MaxLength, c.maxLength)
		}
		var got []string
		for _, v := range c.field.Validations {
			got = append(got, v.Rule)
		}
		if !slices.Equal(got, c.rules) {
			t.Errorf("exportTo %s CEL rules = %q, want %q", name, got, c.rules)
		}
	}
}
