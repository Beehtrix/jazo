// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package v1alpha1

import (
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
)

func TestSchemeRegistersThreeKinds(t *testing.T) {
	s := runtime.NewScheme()
	if err := AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"Tenant", "TenantList", "ApiKey", "ApiKeyList", "ModelDeployment", "ModelDeploymentList"} {
		if !s.Recognizes(GroupVersion.WithKind(kind)) {
			t.Errorf("kind %s not registered", kind)
		}
	}
}

func TestDefaultsAutoscaling(t *testing.T) {
	md := &ModelDeployment{}
	ApplyDefaults(md)
	a := md.Spec.Autoscaling
	if a.MinReplicas != 1 || a.MaxReplicas != 1 || a.QueueTarget != 4 {
		t.Errorf("defaults = %+v, want min 1 max 1 queue 4", a)
	}

	md = &ModelDeployment{}
	md.Spec.Autoscaling.MinReplicas = 2
	ApplyDefaults(md)
	if md.Spec.Autoscaling.MaxReplicas != 2 {
		t.Errorf("MaxReplicas = %d, want 2 (= MinReplicas)", md.Spec.Autoscaling.MaxReplicas)
	}

	md = &ModelDeployment{}
	md.Spec.Autoscaling = Autoscaling{MinReplicas: 1, MaxReplicas: 5, QueueTarget: 9}
	ApplyDefaults(md)
	if md.Spec.Autoscaling.MaxReplicas != 5 || md.Spec.Autoscaling.QueueTarget != 9 {
		t.Errorf("explicit values overwritten: %+v", md.Spec.Autoscaling)
	}
}
