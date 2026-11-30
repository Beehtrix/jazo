// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package tenant_test

import (
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/internal/operator/tenant"
)

func TestKAIDetectorFollowsTheRESTMapper(t *testing.T) {
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{tenant.QueueGVK.GroupVersion()})
	hasKAI := tenant.KAIDetector(mapper)
	if hasKAI() {
		t.Fatal("HasKAI() = true without the Queue kind, want false")
	}
	mapper.Add(tenant.QueueGVK, meta.RESTScopeRoot)
	if !hasKAI() {
		t.Fatal("HasKAI() = false with the Queue kind, want true")
	}
}
