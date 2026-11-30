// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"context"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
)

// Phases of status.phase.
const (
	PhasePending     = "Pending"
	PhaseDownloading = "Downloading"
	PhaseRunning     = "Running"
	PhaseFailed      = "Failed"
)

// crashTailLength is how many trailing characters of the termination message
// of a crashing server container the status keeps.
const crashTailLength = 300

// failure is why a model is Failed: the reason of its warning event (and, for
// RuntimeCrash, of its Ready condition) and the message.
type failure struct{ reason, msg string }

// observe fills the endpoint, the ready replicas and the phase of md, running
// runtime rt, from its Deployment and pods. When the phase is Failed it also
// returns why: a failed download init container (DownloadFailed) or a
// crashing server container (RuntimeCrash). A ready replica makes the model
// Running whatever the other pods do (waiting for a GPU, for instance).
func (r *Reconciler) observe(ctx context.Context, md *v1alpha1.ModelDeployment, rt v1alpha1.Runtime) (failure, error) {
	md.Status.Endpoint = Endpoint(md, rt)
	var dep appsv1.Deployment
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: md.Namespace, Name: md.Name}, &dep)
	if client.IgnoreNotFound(err) != nil {
		return failure{}, fmt.Errorf("get deployment: %w", err)
	}
	if apierrors.IsNotFound(err) {
		// Just applied, not in the cache yet: the Deployment event reconciles again.
		dep = appsv1.Deployment{}
	}
	md.Status.ReadyReplicas = dep.Status.ReadyReplicas
	if md.Status.ReadyReplicas >= 1 {
		md.Status.Phase = PhaseRunning
		return failure{}, nil
	}
	// The pods are read from the API server: caching every pod of the
	// cluster for this would cost more than these occasional lists.
	var pods corev1.PodList
	if err := r.reader().List(ctx, &pods, client.InNamespace(md.Namespace), client.MatchingLabels(selectorLabels(md))); err != nil {
		return failure{}, fmt.Errorf("list pods: %w", err)
	}
	if msg := failedInit(pods.Items); msg != "" {
		md.Status.Phase = PhaseFailed
		return failure{ReasonDownloadFailed, msg}, nil
	}
	if msg := crashedServer(pods.Items, serverContainer(rt)); msg != "" {
		md.Status.Phase = PhaseFailed
		return failure{v1alpha1.ReasonRuntimeCrash, msg}, nil
	}
	md.Status.Phase = PhasePending
	if initRunning(pods.Items) {
		md.Status.Phase = PhaseDownloading
	}
	return failure{}, nil
}

// serverContainer is the name of the inference server container of runtime rt.
func serverContainer(rt v1alpha1.Runtime) string {
	if rt == v1alpha1.RuntimeVLLM {
		return vllmContainer
	}
	return llamaServerContainer
}

// crashedServer describes the first container named name that keeps failing:
// in CrashLoopBackOff, or terminated in error at least twice. The message is
// the end of its termination message (its last log lines, with
// FallbackToLogsOnError). Empty when none: a container running again is not
// crashing, whatever its restart count.
func crashedServer(pods []corev1.Pod, name string) string {
	for _, p := range pods {
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Name != name {
				continue
			}
			term := cs.LastTerminationState.Terminated
			failures := cs.RestartCount
			switch {
			case cs.State.Terminated != nil:
				term = cs.State.Terminated
				if term.ExitCode != 0 {
					failures++
				}
			case cs.State.Waiting != nil:
				if cs.State.Waiting.Reason == "CrashLoopBackOff" {
					failures = max(failures, 2)
				}
			default:
				continue
			}
			if term == nil || term.ExitCode == 0 || failures < 2 {
				continue
			}
			msg := strings.TrimSpace(term.Message)
			if msg == "" {
				msg = fmt.Sprintf("%s (exit code %d)", term.Reason, term.ExitCode)
			}
			if r := []rune(msg); len(r) > crashTailLength {
				msg = string(r[len(r)-crashTailLength:])
			}
			return fmt.Sprintf("le conteneur %s du pod %s échoue en boucle : %s", cs.Name, p.Name, msg)
		}
	}
	return ""
}

// failedInit describes the first init container still failing, as
// kube.FailedInitContainer does for `jazo install`: terminated with a non-zero
// exit code, or waiting (CrashLoopBackOff) after such a termination. Empty when none.
func failedInit(pods []corev1.Pod) string {
	for _, p := range pods {
		for _, cs := range p.Status.InitContainerStatuses {
			var term *corev1.ContainerStateTerminated
			switch {
			case cs.State.Terminated != nil:
				term = cs.State.Terminated
			case cs.State.Waiting != nil:
				term = cs.LastTerminationState.Terminated
			}
			if term == nil || term.ExitCode == 0 {
				continue
			}
			msg := strings.TrimSpace(term.Message)
			if msg == "" {
				msg = fmt.Sprintf("%s (exit code %d)", term.Reason, term.ExitCode)
			}
			return fmt.Sprintf("init container %s of pod %s failed: %s", cs.Name, p.Name, msg)
		}
	}
	return ""
}

// initRunning reports whether an init container of pods is running (the model download).
func initRunning(pods []corev1.Pod) bool {
	for _, p := range pods {
		for _, cs := range p.Status.InitContainerStatuses {
			if cs.State.Running != nil {
				return true
			}
		}
	}
	return false
}
