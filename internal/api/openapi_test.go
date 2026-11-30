// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestOpenAPI_matchesRoutes(t *testing.T) {
	var doc struct {
		OpenAPI string `yaml:"openapi"`
		Info    struct {
			Version string `yaml:"version"`
		} `yaml:"info"`
		Paths      map[string]map[string]any `yaml:"paths"`
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(openapiSpec, &doc); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1") {
		t.Errorf("openapi = %q, want 3.1.x", doc.OpenAPI)
	}
	if doc.Info.Version != "1.0.0-alpha.1" {
		t.Errorf("info.version = %q", doc.Info.Version)
	}
	if _, ok := doc.Components.Schemas["Error"]; !ok {
		t.Error("schema Error missing")
	}
	got := map[string]bool{}
	for path, ops := range doc.Paths {
		for method := range ops {
			got[strings.ToUpper(method)+" "+path] = true
		}
	}
	want := map[string]bool{}
	for _, r := range Routes() {
		want[r.Method+" "+r.Path] = true
	}
	if len(want) == 0 || len(got) == 0 {
		t.Fatalf("empty route set: %d routes, %d openapi operations", len(want), len(got))
	}
	for k := range want {
		if !got[k] {
			t.Errorf("route %s missing from openapi.yaml", k)
		}
	}
	for k := range got {
		if !want[k] {
			t.Errorf("openapi.yaml declares %s, which has no route", k)
		}
	}
}
