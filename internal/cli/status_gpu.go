// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/kube"
)

const (
	gpuResource = corev1.ResourceName("nvidia.com/gpu")
	// kaiRootQueue is the parent of the tenant queues (platform-core, KAI configs).
	kaiRootQueue = "jazo"
)

// kaiQueuesGVR is the KAI Scheduler Queue resource, served on the cloud
// profile only.
var kaiQueuesGVR = schema.GroupVersionResource{Group: "scheduling.run.ai", Version: "v2", Resource: "queues"}

// kaiQueue is the part of a KAI tenant queue that `jazo status` shows.
type kaiQueue struct {
	Name      string
	Quota     float64 // -1: unlimited
	Allocated float64
}

// gpuReport is what `jazo status` knows about GPUs.
type gpuReport struct {
	Nodes     int
	Total     float64
	Allocated float64
	HasKAI    bool
	Queues    []kaiQueue
	QueuesErr error // the queues could not be read (not a missing KAI)
}

// printGPU prints the GPU section: GPU nodes, allocated/total GPUs and the
// KAI queues. A cluster without GPU node or without KAI prints a dash; a read
// error is reported without failing the command.
func printGPU(ctx context.Context, out io.Writer, kc *kube.Client) {
	r, err := readGPU(ctx, kc)
	if err != nil {
		_, _ = fmt.Fprintf(out, "GPU : indisponible (%v)\n", err)
		return
	}
	if r.Nodes == 0 {
		_, _ = fmt.Fprintln(out, "GPU : — (aucun nœud GPU)")
	} else {
		_, _ = fmt.Fprintf(out, "GPU : %d nœud(s) GPU, %s/%s GPU alloués\n", r.Nodes, num(r.Allocated), num(r.Total))
	}
	if r.QueuesErr != nil {
		_, _ = fmt.Fprintf(out, "Files KAI : indisponibles (%v)\n", r.QueuesErr)
		return
	}
	if !r.HasKAI {
		_, _ = fmt.Fprintln(out, "Files KAI : —")
		return
	}
	if len(r.Queues) == 0 {
		_, _ = fmt.Fprintln(out, "Files KAI : aucune file de locataire")
		return
	}
	_, _ = fmt.Fprintln(out, "Files KAI")
	t := newTable(out, "FILE", "QUOTA GPU", "USAGE GPU")
	for _, q := range r.Queues {
		quota := num(q.Quota)
		if q.Quota < 0 {
			quota = "illimité"
		}
		t.row(q.Name, quota, num(q.Allocated))
	}
	t.flush()
}

func readGPU(ctx context.Context, kc *kube.Client) (gpuReport, error) {
	var r gpuReport
	nodes, err := kc.Typed.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return r, fmt.Errorf("lecture des nœuds : %w", err)
	}
	gpuNodes := map[string]bool{}
	for i := range nodes.Items {
		if q := nodes.Items[i].Status.Allocatable[gpuResource]; !q.IsZero() {
			gpuNodes[nodes.Items[i].Name] = true
			r.Nodes++
			r.Total += q.AsApproximateFloat64()
		}
	}
	queues, err := listKAIQueues(ctx, kc)
	if err != nil {
		r.QueuesErr = err
		return r, nil
	}
	r.HasKAI = queues != nil
	for _, q := range queues {
		r.Queues = append(r.Queues, q)
		r.Allocated += q.Allocated
	}
	if r.HasKAI || r.Nodes == 0 {
		return r, nil
	}
	// Without KAI the GPUs are whole devices requested by the pods.
	pods, err := kc.Typed.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return r, fmt.Errorf("lecture des pods : %w", err)
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if !gpuNodes[p.Spec.NodeName] || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		for _, c := range p.Spec.Containers {
			q, ok := c.Resources.Requests[gpuResource]
			if !ok {
				q = c.Resources.Limits[gpuResource]
			}
			r.Allocated += q.AsApproximateFloat64()
		}
	}
	return r, nil
}

// listKAIQueues returns the tenant queues (those whose parent is the root queue jazo), sorted; nil
// without error when the cluster does not serve the KAI Queue API.
func listKAIQueues(ctx context.Context, kc *kube.Client) ([]kaiQueue, error) {
	list, err := kc.Dynamic.Resource(kaiQueuesGVR).List(ctx, metav1.ListOptions{})
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lecture des files KAI : %w", err)
	}
	queues := []kaiQueue{}
	for i := range list.Items {
		// Only the queues under the JAZO root queue: not the root itself nor
		// the queues of the KAI chart (default-queue under default-parent-queue).
		if parent, _, _ := unstructured.NestedString(list.Items[i].Object, "spec", "parentQueue"); parent != kaiRootQueue {
			continue
		}
		queues = append(queues, queueOf(&list.Items[i]))
	}
	sort.Slice(queues, func(i, j int) bool { return queues[i].Name < queues[j].Name })
	return queues, nil
}

func queueOf(u *unstructured.Unstructured) kaiQueue {
	q := kaiQueue{Name: u.GetName()}
	if v, ok, _ := unstructured.NestedFieldNoCopy(u.Object, "spec", "resources", "gpu", "quota"); ok {
		q.Quota = toFloat(v)
	}
	// status.allocated is a ResourceList; the GPU is in fractions of a device
	// (verified against KAI v0.18.7 QueueStatus, the key is assumed to be the
	// device plugin resource name).
	if alloc, ok, _ := unstructured.NestedMap(u.Object, "status", "allocated"); ok {
		if s, isStr := alloc[string(gpuResource)].(string); isStr {
			if qty, err := resource.ParseQuantity(s); err == nil {
				q.Allocated = qty.AsApproximateFloat64()
			}
		} else {
			q.Allocated = toFloat(alloc[string(gpuResource)])
		}
	}
	return q
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	case string:
		if qty, err := resource.ParseQuantity(n); err == nil {
			return qty.AsApproximateFloat64()
		}
	}
	return 0
}

// num formats a GPU count: 2, 0.5.
func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// printWaitingForGPU lists the models that wait for a GPU node, with the
// reason the operator gave.
func printWaitingForGPU(out io.Writer, mds []v1alpha1.ModelDeployment) {
	first := true
	for i := range mds {
		md := &mds[i]
		if !waitingForGPU(md) {
			continue
		}
		if first {
			_, _ = fmt.Fprintln(out, "\nModèles en attente d'un GPU")
			first = false
		}
		c := meta.FindStatusCondition(md.Status.Conditions, v1alpha1.ConditionReady)
		_, _ = fmt.Fprintf(out, "  %s/%s : %s (%s)\n", md.Namespace, md.Name, orDash(md.Status.Phase), c.Reason+" : "+c.Message)
	}
}
