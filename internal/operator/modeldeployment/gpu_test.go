// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
)

// KAI fractions are NonMemoryEnforced: vLLM must not take more than its share,
// so --gpu-memory-utilization is the fraction × 0.9 (0.9 for whole GPUs).
func TestMemoryUtilization(t *testing.T) {
	for gpu, want := range map[v1alpha1.GPUSpec]string{
		{}:                 "0.9",
		{Count: 2}:         "0.9",
		{Fraction: "0.5"}:  "0.45",
		{Fraction: "0.25"}: "0.225",
		{Fraction: "0.1"}:  "0.09",
		{Fraction: "0.33"}: "0.297",
	} {
		if got := memoryUtilization(gpu); got != want {
			t.Errorf("memoryUtilization(%+v) = %q, want %q", gpu, got, want)
		}
	}
}

func node(name string, labels map[string]string) corev1.Node {
	return corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

// The GPU inventory reads the GPU Feature Discovery labels: a GPU node has
// nvidia.com/gpu.present=true, its memory per GPU is nvidia.com/gpu.memory in MiB.
func TestGPUInventory(t *testing.T) {
	inv := gpuInventory([]corev1.Node{
		node("cpu", map[string]string{"nvidia.com/gpu.memory": "81920"}),
		node("l4", map[string]string{"nvidia.com/gpu.present": "true", "nvidia.com/gpu.memory": "23034"}),
		node("h100", map[string]string{"nvidia.com/gpu.present": "true", "nvidia.com/gpu.memory": "81559"}),
		node("unlabelled", map[string]string{"nvidia.com/gpu.present": "true", "nvidia.com/gpu.memory": "lots"}),
	})
	if inv.nodes != 3 || inv.maxMemoryMiB != 81559 {
		t.Errorf("inventory = %+v, want 3 GPU nodes, 81559 MiB", inv)
	}
	if inv := gpuInventory(nil); inv.nodes != 0 || inv.maxMemoryMiB != 0 {
		t.Errorf("empty inventory = %+v", inv)
	}
}

// The budget is the largest GPU memory × share × 0.9, in GiB; it is checked
// only when a node reports its memory.
func TestMemoryProblem(t *testing.T) {
	l4 := inventory{nodes: 1, maxMemoryMiB: 23034}
	if msg := memoryProblem(l4, v1alpha1.GPUSpec{Fraction: "0.25"}, 10); msg != "mémoire GPU insuffisante : 5,0 Gio disponibles, 10 Gio requis" {
		t.Errorf("0.25 of an L4: %q", msg)
	}
	if msg := memoryProblem(l4, v1alpha1.GPUSpec{Fraction: "0.5"}, 10); msg != "" {
		t.Errorf("0.5 of an L4 (10.1 GiB) for 10 GiB: %q, want accepted", msg)
	}
	if msg := memoryProblem(l4, v1alpha1.GPUSpec{}, 10); msg != "" {
		t.Errorf("a whole L4: %q, want accepted", msg)
	}
	if msg := memoryProblem(inventory{nodes: 1}, v1alpha1.GPUSpec{Fraction: "0.05"}, 10); msg != "" {
		t.Errorf("no memory label: %q, want no check", msg)
	}
}

// A vLLM replica reserves its fraction, else spec.gpu.count whole GPUs (1 when unset).
func TestReplicaGPUs(t *testing.T) {
	for gpu, want := range map[v1alpha1.GPUSpec]float64{
		{}:                 1,
		{Count: 1}:         1,
		{Count: 2}:         2,
		{Fraction: "0.5"}:  0.5,
		{Fraction: "0.25"}: 0.25,
	} {
		if got := replicaGPUs(gpu); got != want {
			t.Errorf("replicaGPUs(%+v) = %v, want %v", gpu, got, want)
		}
	}
}
