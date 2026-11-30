// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment_test

import (
	"context"
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator"
	"jazo.ai/platform/internal/operator/modeldeployment"
	"jazo.ai/platform/internal/operator/testutil"
)

// The operator gauges live in the process-wide controller-runtime registry:
// each test uses ModelDeployment names of its own.

func series(t *testing.T, gauge, namespace, name string) []testutil.Series {
	t.Helper()
	return testutil.Gauge(t, gauge, map[string]string{"namespace": namespace, "name": name})
}

// gpuAllocated returns the single jazo_modeldeployment_gpu_allocated series
// of namespace/name, false when there is not exactly one.
func gpuAllocated(t *testing.T, namespace, name string) (testutil.Series, bool) {
	t.Helper()
	s := series(t, "jazo_modeldeployment_gpu_allocated", namespace, name)
	if len(s) != 1 {
		return testutil.Series{}, false
	}
	return s[0], true
}

// phases returns the phases of the jazo_modeldeployment_phase series of namespace/name.
func phases(t *testing.T, namespace, name string) []string {
	t.Helper()
	var out []string
	for _, s := range series(t, "jazo_modeldeployment_phase", namespace, name) {
		out = append(out, s.Labels["phase"])
	}
	return out
}

// setReadyReplicas sets the ready replicas of the Deployment of namespace/name
// (envtest runs no Deployment controller).
func setReadyReplicas(t *testing.T, c client.Client, namespace, name string, n int32) {
	t.Helper()
	var dep appsv1.Deployment
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, &dep); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(dep.DeepCopy())
	dep.Status.Replicas, dep.Status.ReadyReplicas = n, n
	if err := c.Status().Patch(context.Background(), &dep, patch); err != nil {
		t.Fatal(err)
	}
}

func withSimulatedGPUShare(share float64) testutil.Option {
	return func(o *operator.Options) { o.SimulatedGPUShare = share }
}

// With --simulated-gpu-share 0.5, a llama.cpp model counts 0.5 GPU per ready
// replica; the gauge follows readyReplicas, the phase series the phase, and
// every series goes with the ModelDeployment.
func TestGPUAllocatedFollowsReadyReplicasWithSimulatedShare(t *testing.T) {
	env := start(t, withSimulatedGPUShare(0.5))
	const name = "gauge-shared"
	create(t, env.Client, newMD(name, model, "gauge-alias"))
	waitMD(t, env.Client, name, func(md *v1alpha1.ModelDeployment) bool { return isReady(md) && md.Status.Phase == "Pending" })

	testutil.Eventually(t, timeout, func() bool {
		s, ok := gpuAllocated(t, ns, name)
		return ok && s.Value == 0 && slices.Equal(phases(t, ns, name), []string{"Pending"})
	})
	if s, _ := gpuAllocated(t, ns, name); s.Labels["tenant"] != "" || s.Labels["shared"] != "true" {
		t.Errorf("gpu_allocated labels = %v, want tenant=\"\" shared=\"true\" in %s", s.Labels, ns)
	}
	info := series(t, "jazo_modeldeployment_info", ns, name)
	if len(info) != 1 || info[0].Value != 1 || info[0].Labels["model"] != model || info[0].Labels["runtime"] != "llamacpp" ||
		info[0].Labels["revision"] != "" || info[0].Labels["shared"] != "true" || info[0].Labels["tenant"] != "" {
		t.Errorf("jazo_modeldeployment_info = %+v", info)
	}
	var ids []string
	for _, s := range series(t, "jazo_modeldeployment_litellm_model", ns, name) {
		ids = append(ids, s.Labels["model_id"])
	}
	slices.Sort(ids)
	want := []string{id(name, model), id(name, "gauge-alias")}
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Errorf("jazo_modeldeployment_litellm_model model_id = %v, want %v", ids, want)
	}

	setReadyReplicas(t, env.Client, ns, name, 1)
	testutil.Eventually(t, timeout, func() bool {
		s, ok := gpuAllocated(t, ns, name)
		return ok && s.Value == 0.5 && slices.Equal(phases(t, ns, name), []string{"Running"})
	})

	// Removing the alias removes its model ID.
	md := mustMD(t, env, name)
	md.Spec.Aliases = nil
	if err := env.Client.Update(context.Background(), md); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		s := series(t, "jazo_modeldeployment_litellm_model", ns, name)
		return len(s) == 1 && s[0].Labels["model_id"] == id(name, model)
	})

	if err := env.Client.Delete(context.Background(), md); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		_, err := getMD(env.Client, name)
		return apierrors.IsNotFound(err)
	})
	testutil.Eventually(t, timeout, func() bool {
		for _, g := range []string{"jazo_modeldeployment_gpu_allocated", "jazo_modeldeployment_info",
			"jazo_modeldeployment_phase", "jazo_modeldeployment_litellm_model"} {
			if len(series(t, g, ns, name)) != 0 {
				return false
			}
		}
		return true
	})
}

// Without the option a model without GPU counts 0, whatever its ready
// replicas; a dedicated instance carries the name of its tenant.
func TestGPUAllocatedWithoutSimulatedShareIsZero(t *testing.T) {
	env := start(t)
	const tenantNS, name = "tenant-gauge", "gauge-dedicated"
	create(t, env.Client, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: tenantNS, Labels: map[string]string{"jazo.ai/tenant": "gauge"},
	}})
	md := newMD(name, model)
	md.Namespace = tenantNS
	create(t, env.Client, md)
	testutil.Eventually(t, timeout, func() bool {
		got, err := getMDIn(env.Client, tenantNS, name)
		return err == nil && isReady(got)
	})
	setReadyReplicas(t, env.Client, tenantNS, name, 1)
	testutil.Eventually(t, timeout, func() bool {
		got, err := getMDIn(env.Client, tenantNS, name)
		return err == nil && got.Status.Phase == modeldeployment.PhaseRunning &&
			slices.Equal(phases(t, tenantNS, name), []string{"Running"})
	})
	s, ok := gpuAllocated(t, tenantNS, name)
	if !ok || s.Value != 0 || s.Labels["tenant"] != "gauge" || s.Labels["shared"] != "false" {
		t.Errorf("gpu_allocated = %+v (found %v), want 0 with tenant=gauge shared=false", s, ok)
	}
}
