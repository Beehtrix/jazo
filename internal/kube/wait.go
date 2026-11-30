// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
)

var (
	crdGroupKind = schema.GroupKind{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"}
	crdResource  = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}
)

// waitCRDEstablished polls until the CRD reports Established=True.
func (c *Client) waitCRDEstablished(ctx context.Context, name string) error {
	timeout := c.crdTimeout
	if timeout == 0 {
		timeout = defaultCRDTimeout
	}
	interval := time.Second
	if timeout < interval {
		interval = timeout / 10
	}
	err := wait.PollUntilContextTimeout(ctx, interval, timeout, true, func(ctx context.Context) (bool, error) {
		crd, err := c.Dynamic.Resource(crdResource).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return crdEstablished(crd), nil
	})
	if err != nil {
		return fmt.Errorf("wait for CRD %s to be Established: %w", name, err)
	}
	return nil
}

func crdEstablished(crd *unstructured.Unstructured) bool {
	conds, _, _ := unstructured.NestedSlice(crd.Object, "status", "conditions")
	for _, raw := range conds {
		cond, ok := raw.(map[string]any)
		if ok && cond["type"] == "Established" && cond["status"] == "True" {
			return true
		}
	}
	return false
}

// WaitDeploymentsAvailable waits until every named Deployment is Available with
// at least one ready replica. A missing Deployment counts as pending; any other
// API error aborts the wait. On timeout the error lists the ones still pending.
func (c *Client) WaitDeploymentsAvailable(ctx context.Context, ns string, names []string, timeout time.Duration) error {
	var pending []string
	err := wait.PollUntilContextTimeout(ctx, 2*time.Second, timeout, true, func(ctx context.Context) (bool, error) {
		pending = pending[:0]
		for _, n := range names {
			d, err := c.Typed.AppsV1().Deployments(ns).Get(ctx, n, metav1.GetOptions{})
			switch {
			case apierrors.IsNotFound(err):
				pending = append(pending, n)
			case err != nil:
				return false, fmt.Errorf("get deployment %s/%s: %w", ns, n, err)
			case !deploymentAvailable(d):
				pending = append(pending, n)
			}
		}
		return len(pending) == 0, nil
	})
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("waiting for deployments in namespace %s: %w", ns, ctxErr)
	}
	if len(pending) > 0 && wait.Interrupted(err) {
		return fmt.Errorf("deployments not available in namespace %s: %s", ns, strings.Join(pending, ", "))
	}
	return err
}

func deploymentAvailable(d *appsv1.Deployment) bool {
	if d.Status.ReadyReplicas < 1 {
		return false
	}
	for _, cond := range d.Status.Conditions {
		if cond.Type == appsv1.DeploymentAvailable && cond.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}
