// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// InitFailure describes an init container that exited with a non-zero code.
type InitFailure struct {
	Pod, Container, Message string
}

// FailedInitContainer returns the first init container in namespace ns whose
// is still failing: currently terminated with a non-zero exit code, or waiting
// (e.g. CrashLoopBackOff) after a non-zero termination. A container that
// failed once but is now running or succeeded is ignored. Returns nil when none.
func (c *Client) FailedInitContainer(ctx context.Context, ns string) (*InitFailure, error) {
	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pods, err := c.Typed.CoreV1().Pods(ns).List(lctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("lecture des pods de %s : %w", ns, err)
	}
	for _, p := range pods.Items {
		for _, cs := range p.Status.InitContainerStatuses {
			var term *corev1.ContainerStateTerminated
			switch {
			case cs.State.Terminated != nil:
				term = cs.State.Terminated
			case cs.State.Waiting != nil:
				term = cs.LastTerminationState.Terminated
			}
			if term != nil && term.ExitCode != 0 {
				msg := strings.TrimSpace(term.Message)
				if msg == "" {
					msg = fmt.Sprintf("%s (code de sortie %d)", term.Reason, term.ExitCode)
				}
				return &InitFailure{Pod: p.Name, Container: cs.Name, Message: msg}, nil
			}
		}
	}
	return nil, nil
}
