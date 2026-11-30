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

func TestNodeArchitecture_readsFirstNode(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "k3d-jazo-server-0"},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{Architecture: "arm64"}},
	})}
	got, err := c.NodeArchitecture(context.Background())
	if err != nil || got != "arm64" {
		t.Fatalf("NodeArchitecture = %q, %v", got, err)
	}
}

func TestNodeArchitecture_failsWithoutNode(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset()}
	if _, err := c.NodeArchitecture(context.Background()); err == nil {
		t.Fatal("NodeArchitecture succeeded without nodes")
	}
}
