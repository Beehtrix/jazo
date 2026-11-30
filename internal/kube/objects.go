// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// resource returns the dynamic client of gvk in ns (ignored for cluster-scoped kinds).
func (c *Client) resource(gvk schema.GroupVersionKind, ns string) (dynamic.ResourceInterface, error) {
	mapping, err := c.restMapping(gvk)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", gvk.Kind, err)
	}
	if mapping.Scope.Name() != meta.RESTScopeNameNamespace {
		return c.Dynamic.Resource(mapping.Resource), nil
	}
	return c.Dynamic.Resource(mapping.Resource).Namespace(ns), nil
}

// DeleteObject deletes one object; an absent object is not an error. The
// call returns once the deletion is requested: finalizers may keep the
// object a while (see ObjectExists).
func (c *Client) DeleteObject(ctx context.Context, gvk schema.GroupVersionKind, ns, name string) error {
	r, err := c.resource(gvk, ns)
	if err != nil {
		return err
	}
	if err := r.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete %s %s/%s: %w", gvk.Kind, ns, name, err)
	}
	return nil
}

// ObjectExists reports whether the object exists (including while it is
// being deleted).
func (c *Client) ObjectExists(ctx context.Context, gvk schema.GroupVersionKind, ns, name string) (bool, error) {
	obj, err := c.GetObject(ctx, gvk, ns, name)
	return obj != nil, err
}

// GetObject reads one object; an absent object gives nil and no error.
func (c *Client) GetObject(ctx context.Context, gvk schema.GroupVersionKind, ns, name string) (*unstructured.Unstructured, error) {
	r, err := c.resource(gvk, ns)
	if err != nil {
		return nil, err
	}
	obj, err := r.Get(ctx, name, metav1.GetOptions{})
	switch {
	case err == nil:
		return obj, nil
	case apierrors.IsNotFound(err):
		return nil, nil
	default:
		return nil, fmt.Errorf("get %s %s/%s: %w", gvk.Kind, ns, name, err)
	}
}
