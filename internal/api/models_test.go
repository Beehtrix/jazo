// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"slices"
	"strings"
	"testing"

	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/product"
)

func TestCatalog(t *testing.T) {
	e := newEnv(t)
	for _, caller := range []string{"platformAdmin", "adminA", "viewerA", "adminB"} {
		rec := e.call(t, caller, "GET", "/api/v1/catalog", "")
		wantStatus(t, rec, 200, "")
		got := names(t, decode(t, rec), "models")
		if !slices.Contains(got, smallModel) || !slices.IsSorted(got) {
			t.Errorf("%s: catalogue %v", caller, got)
		}
		if strings.Contains(rec.Body.String(), "sha256") || strings.Contains(rec.Body.String(), "https://") {
			t.Errorf("%s: the catalogue exposes sources: %s", caller, rec.Body.String())
		}
	}
	wantStatus(t, e.call(t, "roleless", "GET", "/api/v1/catalog", ""), 403, "forbidden")
	wantStatus(t, e.call(t, "", "GET", "/api/v1/catalog", ""), 401, "unauthenticated")
	var gated bool
	for _, it := range decode(t, e.call(t, "viewerA", "GET", "/api/v1/catalog", ""))["models"].([]any) {
		if m := it.(map[string]any); m["name"] == gatedModel {
			gated = m["gated"] == true
		}
	}
	if !gated {
		t.Errorf("%s must be listed as gated", gatedModel)
	}
}

func TestModels_list(t *testing.T) {
	e := newEnv(t)
	rec := e.call(t, "viewerA", "GET", "/api/v1/models", "")
	wantStatus(t, rec, 200, "")
	if got := names(t, decode(t, rec), "models"); !slices.Equal(got, []string{"shared-one"}) {
		t.Errorf("shared models %v", got)
	}
	m := decode(t, rec)["models"].([]any)[0].(map[string]any)
	if m["shared"] != true || m["tenant"] != "" || m["runtime"] != "llamacpp" || m["servedName"] != smallModel {
		t.Errorf("model = %v", m)
	}
	rec = e.call(t, "viewerA", "GET", "/api/v1/tenants/a/models", "")
	wantStatus(t, rec, 200, "")
	if got := names(t, decode(t, rec), "models"); !slices.Equal(got, []string{"m1"}) {
		t.Errorf("tenant models %v", got)
	}
	m = decode(t, rec)["models"].([]any)[0].(map[string]any)
	if m["tenant"] != "a" || m["shared"] != false || m["servedName"] != "a/"+smallModel {
		t.Errorf("model = %v", m)
	}
	wantStatus(t, e.call(t, "roleless", "GET", "/api/v1/models", ""), 403, "forbidden")
}

func TestModels_createShared(t *testing.T) {
	e := newEnv(t)
	rec := e.call(t, "platformAdmin", "POST", "/api/v1/models", `{"model":"`+vllmModel+`","name":"half","gpuFraction":"0.5","minReplicas":1,"maxReplicas":3}`)
	wantStatus(t, rec, 201, "")
	md, ok := e.fake.Model("jazo-models", "half")
	if !ok || md.Spec.Model != vllmModel || md.Spec.GPU.Fraction != "0.5" || md.Spec.Autoscaling.MaxReplicas != 3 || md.Spec.Autoscaling.QueueTarget != 4 {
		t.Fatalf("stored = %+v", md)
	}
	if got, _ := e.fake.Tenant("default"); !slices.Contains(got.Spec.AllowedModels, vllmModel) {
		t.Errorf("default allowedModels = %v: the served name must be added", got.Spec.AllowedModels)
	}
	want := `jazo model deploy '` + vllmModel + `' --name 'half' --shared --gpu-fraction '0.5' --min '1' --max '3'`
	if got := decode(t, rec)["equivalent"].(map[string]any)["cli"]; got != want {
		t.Errorf("equivalent = %q, want %q", got, want)
	}
	// Defaults: name from the entry, one replica.
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/models", `{"model":"bge-m3"}`), 201, "")
	if md, ok := e.fake.Model("jazo-models", "bge-m3"); !ok || md.Spec.Autoscaling.MinReplicas != 1 || md.Spec.Autoscaling.MaxReplicas != 1 {
		t.Errorf("defaults: %+v", md)
	}
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/models", `{"model":"bge-m3"}`), 409, "conflict")
}

func TestModels_createDedicated(t *testing.T) {
	e := newEnv(t)
	rec := e.call(t, "platformAdmin", "POST", "/api/v1/tenants/a/models", `{"model":"`+vllmModel+`","name":"two","gpuCount":2}`)
	wantStatus(t, rec, 201, "")
	md, ok := e.fake.Model("tenant-a", "two")
	if !ok || md.Spec.GPU.Count != 2 {
		t.Fatalf("stored = %+v", md)
	}
	if got, _ := e.fake.Tenant("a"); !slices.Contains(got.Spec.AllowedModels, "a/"+vllmModel) {
		t.Errorf("a allowedModels = %v", got.Spec.AllowedModels)
	}
	want := `jazo model deploy '` + vllmModel + `' --name 'two' --tenant 'a' --gpu-count '2' --min '1' --max '1'`
	if got := decode(t, rec)["equivalent"].(map[string]any)["cli"]; got != want {
		t.Errorf("equivalent = %q, want %q", got, want)
	}
}

func TestModels_createRefusals(t *testing.T) {
	base := newEnv(t)
	for name, body := range map[string]string{
		"unknown":         `{"model":"nope"}`,
		"gated":           `{"model":"` + gatedModel + `"}`,
		"no model":        `{}`,
		"bad name":        `{"model":"` + smallModel + `","name":"Bad_Name"}`,
		"name too long":   `{"model":"` + smallModel + `","name":"` + strings.Repeat("a", 64) + `"}`,
		"fraction":        `{"model":"` + vllmModel + `","gpuFraction":"1"}`,
		"fraction type":   `{"model":"` + vllmModel + `","gpuFraction":0.5}`,
		"count 0":         `{"model":"` + vllmModel + `","gpuCount":0}`,
		"count float":     `{"model":"` + vllmModel + `","gpuCount":1.5}`,
		"count huge":      `{"model":"` + vllmModel + `","gpuCount":99999999999}`,
		"both":            `{"model":"` + vllmModel + `","gpuCount":1,"gpuFraction":"0.5"}`,
		"gpu on llamacpp": `{"model":"` + smallModel + `","gpuCount":1}`,
		"min 0":           `{"model":"` + smallModel + `","minReplicas":0}`,
		"max below min":   `{"model":"` + smallModel + `","minReplicas":3,"maxReplicas":2}`,
		"unknown field":   `{"model":"` + smallModel + `","aliases":["x"]}`,
		"tenant in body":  `{"model":"` + smallModel + `","tenant":"a"}`,
	} {
		for _, path := range []string{"/api/v1/models", "/api/v1/tenants/a/models"} {
			e := base.reset()
			wantStatus(t, e.call(t, "platformAdmin", "POST", path, body), 400, "invalid_request")
			if c := e.fake.Calls(); len(c) != 0 {
				t.Errorf("%s %s: backend called: %v", name, path, c)
			}
		}
	}
}

func TestModels_createConflicts(t *testing.T) {
	e := newEnv(t)
	// A shared instance serves the catalogue name: another namespace declaring
	// it is refused (the operator would give it to the oldest declarer).
	e.fake.AddModel(modelObj("tenant-b", "other", smallModel))
	other := modelObj("tenant-b", "aliased", smallModel)
	other.Spec.Aliases = []string{vllmModel}
	e.fake.AddModel(other)
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/models", `{"model":"`+vllmModel+`","name":"fresh"}`), 409, "conflict")
	if _, ok := e.fake.Model("jazo-models", "fresh"); ok {
		t.Error("the conflicting instance was applied")
	}
	// A dedicated instance serves "<tenant>/<model>": no conflict.
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/tenants/a/models", `{"model":"`+vllmModel+`","name":"fresh"}`), 201, "")
}

func TestModels_createNeedsItsOwner(t *testing.T) {
	e := newEnv(t)
	wantStatus(t, e.call(t, "platformAdmin", "DELETE", "/api/v1/tenants/a", `{"confirm":"a"}`), 200, "")
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/tenants/a/models", `{"model":"`+smallModel+`"}`), 404, "not_found")
	// Shared instances are owned by the tenant default; without it: 409.
	e2 := newEnv(t)
	if err := e2.fake.DeleteTenant(t.Context(), "default"); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, e2.call(t, "platformAdmin", "POST", "/api/v1/models", `{"model":"bge-m3"}`), 409, "conflict")
}

func TestModels_deleteShared(t *testing.T) {
	e := newEnv(t)
	rec := e.call(t, "platformAdmin", "DELETE", "/api/v1/models/shared-one", "")
	wantStatus(t, rec, 200, "")
	if _, ok := e.fake.Model("jazo-models", "shared-one"); ok {
		t.Error("still there")
	}
	if got := decode(t, rec)["equivalent"].(map[string]any)["cli"]; got != `jazo model delete 'shared-one' --shared` {
		t.Errorf("equivalent = %v", got)
	}
	wantStatus(t, e.call(t, "platformAdmin", "DELETE", "/api/v1/models/shared-one", ""), 404, "not_found")
	wantStatus(t, e.call(t, "platformAdmin", "DELETE", "/api/v1/models/Bad_Name", ""), 404, "not_found")
}

func TestModels_deleteDedicatedPrunesAllowedModels(t *testing.T) {
	e := newEnv(t)
	e.fake.AddTenant(tenantObj("a", "A", "a/"+smallModel, "keep-me"))
	rec := e.call(t, "platformAdmin", "DELETE", "/api/v1/tenants/a/models/m1", "")
	wantStatus(t, rec, 200, "")
	got, _ := e.fake.Tenant("a")
	if !slices.Equal(got.Spec.AllowedModels, []string{"keep-me"}) {
		t.Errorf("allowedModels = %v", got.Spec.AllowedModels)
	}
	if got := decode(t, rec)["equivalent"].(map[string]any)["cli"]; got != `jazo model delete 'm1' --tenant 'a'` {
		t.Errorf("equivalent = %v", got)
	}
	// Another tenant's instance is not reachable through this tenant.
	wantStatus(t, e.call(t, "platformAdmin", "DELETE", "/api/v1/tenants/a/models/m2", ""), 404, "not_found")
	if _, ok := e.fake.Model("tenant-b", "m2"); !ok {
		t.Error("an instance of b was deleted through a")
	}
}

func TestModels_deleteRefusesPlatformManaged(t *testing.T) {
	e := newEnv(t)
	md := modelObj("jazo-models", "managed", smallModel)
	md.Labels = map[string]string{product.FluxKustomizationLabel: "models"}
	e.fake.AddModel(md)
	wantStatus(t, e.call(t, "platformAdmin", "DELETE", "/api/v1/models/managed", ""), 409, "conflict")
	if _, ok := e.fake.Model("jazo-models", "managed"); !ok {
		t.Error("a platform-managed instance was deleted")
	}
}

func TestModels_allowedModelsFailureIsAWarning(t *testing.T) {
	e := newEnv(t)
	e.fake.Fail("AddAllowedModels", errTest(canary))
	rec := e.call(t, "platformAdmin", "POST", "/api/v1/models", `{"model":"bge-m3"}`)
	wantStatus(t, rec, 201, "")
	if strings.Contains(rec.Body.String(), canary) || len(decode(t, rec)["warnings"].([]any)) != 1 {
		t.Errorf("body = %s", rec.Body.String())
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }

func TestModels_replicaAndGPUBounds(t *testing.T) {
	base := newEnv(t)
	for body, ok := range map[string]bool{
		`{"model":"` + smallModel + `","minReplicas":64,"maxReplicas":64}`: true,
		`{"model":"` + smallModel + `","minReplicas":1,"maxReplicas":65}`:  false,
		`{"model":"` + smallModel + `","minReplicas":65,"maxReplicas":65}`: false,
		`{"model":"` + vllmModel + `","gpuCount":8}`:                       true,
		`{"model":"` + vllmModel + `","gpuCount":9}`:                       false,
	} {
		for _, path := range []string{"/api/v1/models", "/api/v1/tenants/a/models"} {
			e := base.reset()
			rec := e.call(t, "platformAdmin", "POST", path, body)
			if ok {
				wantStatus(t, rec, 201, "")
				continue
			}
			wantStatus(t, rec, 400, "invalid_request")
			if w := e.fake.Writes(); len(w) != 0 {
				t.Errorf("%s %s: wrote %v", path, body, w)
			}
		}
	}
}

// A tenant that exists but is not Ready has no namespace yet: 409, nothing applied.
func TestModels_createNeedsAReadyOwner(t *testing.T) {
	e := newEnv(t)
	e.fake.AddTenant(notReady(tenantObj("a", "A")))
	rec := e.call(t, "platformAdmin", "POST", "/api/v1/tenants/a/models", `{"model":"`+smallModel+`","name":"n"}`)
	wantStatus(t, rec, 409, "conflict")
	if !strings.Contains(rec.Body.String(), "pas encore prêt") {
		t.Errorf("message = %s", rec.Body.String())
	}
	e.fake.AddTenant(notReady(tenantObj("default", "D")))
	wantStatus(t, e.call(t, "platformAdmin", "POST", "/api/v1/models", `{"model":"`+smallModel+`","name":"n"}`), 409, "conflict")
	if w := e.fake.Writes(); len(w) != 0 {
		t.Errorf("applied despite a tenant that is not ready: %v", w)
	}
}

// No library text in a 400: a catalogue entry whose default instance name is
// not a DNS label gets one fixed French sentence.
func TestModels_invalidDefaultNameIsAFixedSentence(t *testing.T) {
	cat, err := catalog.Load(strings.NewReader(`apiVersion: jazo.ai/v1alpha1
kind: ModelCatalog
models:
  - name: Qwen.Upper
    runtime: llamacpp
    source:
      url: https://example.org/q.gguf
      sha256: "0000000000000000000000000000000000000000000000000000000000000000"
    license: MIT
`))
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	e.cat = cat
	e.reset()
	for _, path := range []string{"/api/v1/models", "/api/v1/tenants/a/models"} {
		rec := e.call(t, "platformAdmin", "POST", path, `{"model":"Qwen.Upper"}`)
		wantStatus(t, rec, 400, "invalid_request")
		for _, english := range []string{"RFC", "lowercase", "must", "label", "Qwen.Upper"} {
			if strings.Contains(rec.Body.String(), english) {
				t.Errorf("%s: library or echoed text %q in %s", path, english, rec.Body.String())
			}
		}
	}
	if w := e.fake.Writes(); len(w) != 0 {
		t.Errorf("wrote %v", w)
	}
}
