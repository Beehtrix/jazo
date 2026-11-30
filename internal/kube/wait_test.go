// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func unwrapAll(err error) error {
	for {
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return err
		}
		err = u.Unwrap()
	}
}

func deployment(name string, available bool, ready int32) *appsv1.Deployment {
	status := corev1.ConditionFalse
	if available {
		status = corev1.ConditionTrue
	}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "demo"},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: ready,
			Conditions:    []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: status}},
		},
	}
}

func TestWaitDeploymentsAvailable_succeeds(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(deployment("a", true, 1))}
	if err := c.WaitDeploymentsAvailable(context.Background(), "demo", []string{"a"}, 5*time.Second); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWaitDeploymentsAvailable_timesOutWithName(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(
		deployment("ok", true, 1),
		deployment("stuck", false, 0),
	)}
	err := c.WaitDeploymentsAvailable(context.Background(), "demo", []string{"ok", "stuck", "missing"}, 300*time.Millisecond)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !contains(err.Error(), "stuck") || !contains(err.Error(), "missing") || contains(err.Error(), "ok,") {
		t.Errorf("error should list unavailable deployments only: %v", err)
	}
}

func TestWaitDeploymentsAvailable_requiresBothConditions(t *testing.T) {
	cases := map[string]*appsv1.Deployment{
		"available-but-no-ready-replicas": deployment("d", true, 0),
		"ready-but-not-available":         deployment("d", false, 1),
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			c := &Client{Typed: kubefake.NewSimpleClientset(d)}
			err := c.WaitDeploymentsAvailable(context.Background(), "demo", []string{"d"}, 100*time.Millisecond)
			if err == nil || !contains(err.Error(), "d") {
				t.Errorf("want not-available error naming d, got %v", err)
			}
		})
	}
}

func TestWaitDeploymentsAvailable_surfacesAPIError(t *testing.T) {
	cs := kubefake.NewSimpleClientset()
	cs.PrependReactor("get", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	c := &Client{Typed: cs}
	err := c.WaitDeploymentsAvailable(context.Background(), "demo", []string{"d"}, time.Second)
	if err == nil || !contains(err.Error(), "connection refused") {
		t.Errorf("want underlying error, got %v", err)
	}
}

func TestWaitDeploymentsAvailable_cancelledContext(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(deployment("d", false, 0))}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := c.WaitDeploymentsAvailable(ctx, "demo", []string{"d"}, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("want context.Canceled, got %v", err)
	}
}
