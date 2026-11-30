// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func podWithInit(name string, st corev1.ContainerStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "jazo-models"},
		Status:     corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{st}},
	}
}

func TestFailedInitContainer_returnsTerminationMessage(t *testing.T) {
	const msg = "allowInternet est désactivé et aucun miroir n'est configuré : impossible de télécharger le modèle"
	c := &Client{Typed: kubefake.NewSimpleClientset(
		podWithInit("healthy", corev1.ContainerStatus{Name: "fetch-model",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}}),
		podWithInit("llamacpp-abc", corev1.ContainerStatus{Name: "fetch-model",
			State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Message: msg + "\n"}}}),
	)}
	got, err := c.FailedInitContainer(context.Background(), "jazo-models")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Pod != "llamacpp-abc" || got.Container != "fetch-model" || got.Message != msg {
		t.Fatalf("got %+v", got)
	}
}

func TestFailedInitContainer_noMessageUsesReasonAndCode(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(
		podWithInit("p", corev1.ContainerStatus{Name: "init",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 2, Reason: "Error"}}}),
	)}
	got, err := c.FailedInitContainer(context.Background(), "jazo-models")
	if err != nil || got == nil || got.Message != "Error (code de sortie 2)" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestFailedInitContainer_noneFailing(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(
		podWithInit("p", corev1.ContainerStatus{Name: "init",
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}),
	)}
	got, err := c.FailedInitContainer(context.Background(), "jazo-models")
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestFailedInitContainer_ignoresStaleTermination(t *testing.T) {
	stale := corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Message: "réseau"}}
	cases := map[string]corev1.ContainerState{
		"failed once then succeeded": {Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}},
		"failed once then running":   {Running: &corev1.ContainerStateRunning{}},
	}
	for name, cur := range cases {
		t.Run(name, func(t *testing.T) {
			c := &Client{Typed: kubefake.NewSimpleClientset(
				podWithInit("p", corev1.ContainerStatus{Name: "fetch-model", State: cur, LastTerminationState: stale}),
			)}
			got, err := c.FailedInitContainer(context.Background(), "jazo-models")
			if err != nil || got != nil {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestFailedInitContainer_crashLoopBackOffReported(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(
		podWithInit("p", corev1.ContainerStatus{Name: "fetch-model",
			State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Message: "échec"}}}),
	)}
	got, err := c.FailedInitContainer(context.Background(), "jazo-models")
	if err != nil || got == nil || got.Message != "échec" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestFailedInitContainer_currentlyTerminatedNonZeroReported(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(
		podWithInit("p", corev1.ContainerStatus{Name: "fetch-model",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 3, Message: "boom"}}}),
	)}
	got, err := c.FailedInitContainer(context.Background(), "jazo-models")
	if err != nil || got == nil || got.Message != "boom" {
		t.Fatalf("got %+v, %v", got, err)
	}
}
