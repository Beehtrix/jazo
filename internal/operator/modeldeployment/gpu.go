// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
)

// GPU nodes as GPU Feature Discovery (NVIDIA GPU Operator) labels them.
const (
	// LabelGPUPresent marks a node with an NVIDIA GPU; the vLLM pods select it.
	LabelGPUPresent = "nvidia.com/gpu.present"
	// LabelGPUMemory is the memory of one GPU of the node, in MiB.
	LabelGPUMemory = "nvidia.com/gpu.memory"
	// ResourceGPU is the extended resource of a whole NVIDIA GPU.
	ResourceGPU corev1.ResourceName = "nvidia.com/gpu"

	// memoryHeadroom is the part of its GPU share vLLM may use: KAI fractions
	// are NonMemoryEnforced, so the share is the only bound (ADR 0009).
	memoryHeadroom = 0.9
)

// inventory summarises the GPU nodes of the cluster.
type inventory struct {
	// nodes is the number of nodes labelled nvidia.com/gpu.present=true.
	nodes int
	// maxMemoryMiB is the largest nvidia.com/gpu.memory among them; 0 when none reports it.
	maxMemoryMiB int64
}

// gpuInventory summarises nodes.
func gpuInventory(nodes []corev1.Node) inventory {
	var inv inventory
	for _, n := range nodes {
		if n.Labels[LabelGPUPresent] != "true" {
			continue
		}
		inv.nodes++
		if mem, err := strconv.ParseInt(n.Labels[LabelGPUMemory], 10, 64); err == nil && mem > inv.maxMemoryMiB {
			inv.maxMemoryMiB = mem
		}
	}
	return inv
}

// gpuNodes lists the GPU nodes from the API server. Only a vLLM
// ModelDeployment calls it: the llama.cpp path never reads nodes, and no
// node informer is started (the requeue while Pending observes them).
func (r *Reconciler) gpuNodes(ctx context.Context) (inventory, error) {
	var nodes corev1.NodeList
	if err := r.reader().List(ctx, &nodes, client.MatchingLabels{LabelGPUPresent: "true"}); err != nil {
		return inventory{}, fmt.Errorf("list GPU nodes: %w", err)
	}
	return gpuInventory(nodes.Items), nil
}

// share is the part of one GPU a replica gets: its fraction, else 1 (whole
// GPUs: vLLM uses one of them per replica unless tensor parallelism is set).
func share(gpu v1alpha1.GPUSpec) float64 {
	if gpu.Fraction == "" {
		return 1
	}
	f, err := strconv.ParseFloat(gpu.Fraction, 64)
	if err != nil || f <= 0 || f >= 1 {
		// The schema rejects such a fraction; never exceed one GPU.
		return 1
	}
	return f
}

// replicaGPUs is the GPUs one vLLM replica reserves: its fraction, else its
// whole GPUs (spec.gpu.count, 1 when unset).
func replicaGPUs(gpu v1alpha1.GPUSpec) float64 {
	if gpu.Fraction == "" && gpu.Count > 1 {
		return float64(gpu.Count)
	}
	return share(gpu)
}

// memoryUtilization is the --gpu-memory-utilization of vLLM: share × 0.9,
// computed in thousandths so that the flag is exact ("0.45", not 0.45000000000000001).
func memoryUtilization(gpu v1alpha1.GPUSpec) string {
	thousandths := math.Round(share(gpu) * memoryHeadroom * 1000)
	return strconv.FormatFloat(thousandths/1000, 'f', -1, 64)
}

// memoryProblem explains why the GPU share of gpu cannot hold a model needing
// minGiB, empty when it can or when no node reports its GPU memory.
func memoryProblem(inv inventory, gpu v1alpha1.GPUSpec, minGiB int) string {
	if inv.maxMemoryMiB == 0 || minGiB <= 0 {
		return ""
	}
	budget := float64(inv.maxMemoryMiB) / 1024 * share(gpu) * memoryHeadroom
	if budget >= float64(minGiB) {
		return ""
	}
	// Truncated, not rounded: 9.97 GiB must not read as the 10 required.
	shown := math.Floor(budget*10) / 10
	return fmt.Sprintf("mémoire GPU insuffisante : %s Gio disponibles, %d Gio requis",
		strings.Replace(strconv.FormatFloat(shown, 'f', 1, 64), ".", ",", 1), minGiB)
}
