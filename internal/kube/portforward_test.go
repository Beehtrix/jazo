// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/streaming/pkg/httpstream"
)

func lokiPod(name, ns string, labels map[string]string, ready bool) *corev1.Pod {
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels},
		Status: corev1.PodStatus{Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: st}}},
	}
}

var lokiLabels = map[string]string{"app.kubernetes.io/name": "loki", "app.kubernetes.io/component": "single-binary"}

const lokiSel = "app.kubernetes.io/name=loki,app.kubernetes.io/component=single-binary"

func TestReadyPod_firstReadyOfTheSelector(t *testing.T) {
	deleting := lokiPod("loki-0", "jazo-monitoring", lokiLabels, true)
	deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	deleting.Finalizers = []string{"test"}
	c := &Client{Typed: kubefake.NewSimpleClientset(
		deleting,
		lokiPod("loki-1", "jazo-monitoring", lokiLabels, false),
		lokiPod("other", "jazo-monitoring", map[string]string{"app.kubernetes.io/name": "grafana"}, true),
		lokiPod("loki-x", "elsewhere", lokiLabels, true),
		lokiPod("loki-2", "jazo-monitoring", lokiLabels, true),
	)}
	got, err := c.readyPod(t.Context(), "jazo-monitoring", lokiSel)
	if err != nil || got != "loki-2" {
		t.Errorf("readyPod = %q, %v; want loki-2", got, err)
	}
}

func TestPortForward_noReadyPod(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(lokiPod("loki-0", "jazo-monitoring", lokiLabels, false))}
	_, stop, err := c.PortForward(t.Context(), "jazo-monitoring", lokiSel, 3100)
	if !errors.Is(err, ErrNoReadyPod) || !strings.Contains(err.Error(), "jazo-monitoring") {
		t.Errorf("err = %v, want ErrNoReadyPod naming the namespace", err)
	}
	if stop != nil {
		t.Error("stop must be nil on error")
	}
}

func TestPortForward_needsRESTConfig(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset(lokiPod("loki-0", "jazo-monitoring", lokiLabels, true))}
	if _, _, err := c.PortForward(t.Context(), "jazo-monitoring", lokiSel, 3100); err == nil {
		t.Error("want an error for a client built without a kubeconfig")
	}
}

// stalledDialer never answers the upgrade until release is closed, as an API
// server that stalls the SPDY upgrade.
type stalledDialer struct{ release chan struct{} }

func (d stalledDialer) Dial(...string) (httpstream.Connection, string, error) {
	<-d.release
	return nil, "", errors.New("released")
}

func stalled(t *testing.T) stalledDialer {
	d := stalledDialer{release: make(chan struct{})}
	t.Cleanup(func() { close(d.release) })
	return d
}

func TestPortForward_stalledUpgradeTimesOut(t *testing.T) {
	prev := portForwardTimeout
	portForwardTimeout = 50 * time.Millisecond
	t.Cleanup(func() { portForwardTimeout = prev })
	s0 := time.Now()
	_, stop, err := forward(t.Context(), stalled(t), "jazo-monitoring", "loki-0", 3100)
	if err == nil || !strings.Contains(err.Error(), "pas prêt après") || stop != nil {
		t.Errorf("err = %v, stop nil = %t; want the timeout error and no stop", err, stop == nil)
	}
	if d := time.Since(s0); d > 500*time.Millisecond {
		t.Errorf("returned after %s, want right after the 50ms timeout", d)
	}
}

func TestPortForward_canceledDuringDial(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	s0 := time.Now()
	_, stop, err := forward(ctx, stalled(t), "jazo-monitoring", "loki-0", 3100)
	if !errors.Is(err, context.Canceled) || stop != nil {
		t.Errorf("err = %v, stop nil = %t; want context.Canceled and no stop", err, stop == nil)
	}
	if d := time.Since(s0); d > 500*time.Millisecond {
		t.Errorf("returned after %s, want right after the cancellation", d)
	}
}
