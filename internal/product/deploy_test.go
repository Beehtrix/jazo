// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package product

import (
	"errors"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
)

const testCatalog = `apiVersion: jazo.ai/v1alpha1
kind: ModelCatalog
models:
  - name: small.model
    runtime: llamacpp
    source:
      url: https://example.org/small.gguf
      sha256: "0000000000000000000000000000000000000000000000000000000000000000"
    license: Apache-2.0
  - name: big-model
    runtime: vllm
    source:
      repo: org/big
      revision: 0123456789abcdef0123456789abcdef01234567
    license: Apache-2.0
    minGpuMemoryGiB: 16
    contextLength: 4096
  - name: locked
    runtime: llamacpp
    license: other
    gated: true
`

func loadTestCatalog(t *testing.T) catalog.Catalog {
	t.Helper()
	c, err := catalog.Load(strings.NewReader(testCatalog))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBuildModelDeployment(t *testing.T) {
	cat := loadTestCatalog(t)
	md, err := BuildModelDeployment(DeployRequest{Model: "small.model", Tenant: "acme", MinReplicas: 1, MaxReplicas: 2}, cat)
	if err != nil {
		t.Fatal(err)
	}
	if md.Namespace != "tenant-acme" || md.Name != "small-model" || md.Spec.Model != "small.model" ||
		md.Spec.Autoscaling.QueueTarget != DefaultQueueTarget || md.Spec.Autoscaling.MaxReplicas != 2 {
		t.Errorf("got %s/%s %+v", md.Namespace, md.Name, md.Spec)
	}
	md, err = BuildModelDeployment(DeployRequest{Model: "big-model", Name: "half", GPUFraction: "0.5", MinReplicas: 1, MaxReplicas: 1}, cat)
	if err != nil || md.Namespace != SharedNamespace || md.Spec.GPU != (v1alpha1.GPUSpec{Fraction: "0.5"}) {
		t.Errorf("got %+v, %v", md, err)
	}
}

func TestBuildModelDeployment_refusals(t *testing.T) {
	cat := loadTestCatalog(t)
	ok := DeployRequest{Model: "small.model", MinReplicas: 1, MaxReplicas: 1}
	for name, mut := range map[string]func(*DeployRequest){
		"unknown":         func(r *DeployRequest) { r.Model = "nope" },
		"gated":           func(r *DeployRequest) { r.Model = "locked" },
		"gpu on llamacpp": func(r *DeployRequest) { r.GPUCount = 1 },
		"both gpu":        func(r *DeployRequest) { r.Model = "big-model"; r.GPUCount = 1; r.GPUFraction = "0.5" },
		"fraction 1":      func(r *DeployRequest) { r.Model = "big-model"; r.GPUFraction = "1" },
		"fraction 0.0":    func(r *DeployRequest) { r.Model = "big-model"; r.GPUFraction = "0.0" },
		"fraction 3dec":   func(r *DeployRequest) { r.Model = "big-model"; r.GPUFraction = "0.125" },
		"negative count":  func(r *DeployRequest) { r.Model = "big-model"; r.GPUCount = -1 },
		"tenant+shared":   func(r *DeployRequest) { r.Tenant = "a"; r.Shared = true },
		"bad name":        func(r *DeployRequest) { r.Name = "Bad_Name" },
		"min 0":           func(r *DeployRequest) { r.MinReplicas = 0 },
		"max<min":         func(r *DeployRequest) { r.MinReplicas = 3; r.MaxReplicas = 2 },
		"queue<0":         func(r *DeployRequest) { r.QueueTarget = -1 },
	} {
		req := ok
		mut(&req)
		_, err := BuildModelDeployment(req, cat)
		var inv *InvalidError
		if !errors.As(err, &inv) {
			t.Errorf("%s: got %v, want an *InvalidError", name, err)
		}
	}
}

func md(ns, name, model string, aliases ...string) *v1alpha1.ModelDeployment {
	return &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec:       v1alpha1.ModelDeploymentSpec{Model: model, Aliases: aliases},
	}
}

func TestCheckNamesFree(t *testing.T) {
	c := newFake(t, nil, md("tenant-a", "x", "m", "shared-alias"), md(SharedNamespace, "s", "qwen"))
	ctx := t.Context()
	var taken *NameTakenError
	if err := CheckNamesFree(ctx, c, md("tenant-b", "y", "m", "shared-alias")); !errors.As(err, &taken) || taken.Namespace != "tenant-a" || taken.What != "alias" {
		t.Errorf("alias of another namespace: %v", err)
	}
	if err := CheckNamesFree(ctx, c, md(SharedNamespace, "s2", "tenant-a/m")); err != nil {
		t.Errorf("free served name: %v", err)
	}
	if err := CheckNamesFree(ctx, c, md(SharedNamespace, "s3", "qwen", "z")); err != nil {
		t.Errorf("same namespace is no conflict: %v", err)
	}
	// Dedicated instance: only aliases are checked.
	if err := CheckNamesFree(ctx, c, md("tenant-b", "y", "qwen")); err != nil {
		t.Errorf("dedicated served name: %v", err)
	}
}

func TestPruneAllowedModels(t *testing.T) {
	ctx := t.Context()
	tenant := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "a"}, Spec: v1alpha1.TenantSpec{AllowedModels: []string{"a/m", "a/n", "keep"}}}
	other := md("tenant-a", "other", "n")
	gone := md("tenant-a", "gone", "m", "keep")
	c := newFake(t, nil, tenant, other)
	r, err := PruneAllowedModels(ctx, c, gone)
	if err != nil || r.Owner != "a" || !slices.Equal(r.Removed, []string{"a/m", "keep"}) || len(r.Kept) != 0 {
		t.Fatalf("got %+v, %v", r, err)
	}
	got, _ := c.GetTenant(ctx, "a")
	if !slices.Equal(got.Spec.AllowedModels, []string{"a/n"}) {
		t.Errorf("allowedModels = %v", got.Spec.AllowedModels)
	}
	// The last allowed model stays.
	if err := c.C.Delete(ctx, other); err != nil {
		t.Fatal(err)
	}
	r, err = PruneAllowedModels(ctx, c, other)
	if err != nil || !slices.Equal(r.Kept, []string{"a/n"}) || len(r.Removed) != 0 {
		t.Errorf("last model: %+v, %v", r, err)
	}
	// No tenant, no owner.
	if r, err := PruneAllowedModels(ctx, c, md("tenant-zz", "q", "m")); err != nil || len(r.Removed) != 0 {
		t.Errorf("missing tenant: %+v, %v", r, err)
	}
	if r, err := PruneAllowedModels(ctx, c, md("elsewhere", "q", "m")); err != nil || r.Owner != "" {
		t.Errorf("no owner: %+v, %v", r, err)
	}
}
