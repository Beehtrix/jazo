// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"fmt"
	"strconv"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/api/v1alpha1"
)

// The ServiceMonitor (Prometheus Operator) and the ScaledObject (KEDA) are
// rendered as unstructured objects: the operator does not depend on their Go types.

var (
	// ServiceMonitorGVK is the Prometheus Operator kind scraping /metrics of the model servers.
	ServiceMonitorGVK = schema.GroupVersionKind{Group: "monitoring.coreos.com", Version: "v1", Kind: "ServiceMonitor"}
	// ScaledObjectGVK is the KEDA kind scaling the Deployment on the request queue.
	ScaledObjectGVK = schema.GroupVersionKind{Group: "keda.sh", Version: "v1alpha1", Kind: "ScaledObject"}
)

const (
	// prometheusAddress is the Prometheus of kube-prometheus-stack in jazo-monitoring.
	prometheusAddress = "http://kube-prometheus-stack-prometheus.jazo-monitoring.svc:9090"
	// pollingInterval is how often, in seconds, KEDA evaluates the trigger.
	pollingInterval = 15
)

// newUnstructured returns an object of kind gvk named after md, with the
// labels and controller reference of every rendered object.
func newUnstructured(gvk schema.GroupVersionKind, md *v1alpha1.ModelDeployment, spec map[string]any) *unstructured.Unstructured {
	l := map[string]any{}
	for k, v := range labels(md) {
		l[k] = v
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":      md.Name,
			"namespace": md.Namespace,
			"labels":    l,
			"ownerReferences": []any{map[string]any{
				"apiVersion": v1alpha1.GroupVersion.String(),
				"kind":       "ModelDeployment",
				"name":       md.Name,
				"uid":        string(md.UID),
				"controller": true,
			}},
		},
		"spec": spec,
	}}
	u.SetGroupVersionKind(gvk)
	return u
}

// serviceMonitor scrapes the server metrics (/metrics of llama-server and of vLLM) of the Service of md every 30 s.
func (w workload) serviceMonitor() *unstructured.Unstructured {
	sel := map[string]any{}
	for k, v := range selectorLabels(w.md) {
		sel[k] = v
	}
	return newUnstructured(ServiceMonitorGVK, w.md, map[string]any{
		"selector": map[string]any{"matchLabels": sel},
		"endpoints": []any{map[string]any{
			"port":     portName,
			"path":     "/metrics",
			"interval": "30s",
		}},
	})
}

// QueueQuery is the PromQL expression of the scaling signal of the servers of
// md, running runtime rt. llama.cpp: the requests waiting for a slot
// (llamacpp:requests_deferred). vLLM: the requests in flight, running plus
// waiting: its waiting gauge stays at 0 until the batch is full (max_num_seqs,
// 256 or more), so it would not react before that. vLLM always exports both
// gauges. namespace and pod come from the scrape; the target per replica is
// spec.autoscaling.queueTarget.
func QueueQuery(md *v1alpha1.ModelDeployment, rt v1alpha1.Runtime) string {
	sum := func(metric string) string {
		return fmt.Sprintf(`sum(%s{namespace=%q,pod=~"%s-.*"})`, metric, md.Namespace, md.Name)
	}
	if rt == v1alpha1.RuntimeVLLM {
		return sum("vllm:num_requests_running") + " + " + sum("vllm:num_requests_waiting")
	}
	return sum("llamacpp:requests_deferred")
}

// scaledObject scales the Deployment of md between the autoscaling bounds,
// targeting queueTarget (see QueueQuery) per replica.
func (w workload) scaledObject() *unstructured.Unstructured {
	a := w.md.Spec.Autoscaling
	return newUnstructured(ScaledObjectGVK, w.md, map[string]any{
		"scaleTargetRef":  map[string]any{"kind": "Deployment", "name": w.md.Name},
		"minReplicaCount": int64(a.MinReplicas),
		"maxReplicaCount": int64(a.MaxReplicas),
		"pollingInterval": int64(pollingInterval),
		"triggers": []any{map[string]any{
			"type": "prometheus",
			"metadata": map[string]any{
				"serverAddress":       prometheusAddress,
				"query":               QueueQuery(w.md, w.runtime),
				"threshold":           strconv.Itoa(int(a.QueueTarget)),
				"activationThreshold": "1",
			},
		}},
	})
}
