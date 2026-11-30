// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"bytes"
	"context"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SecretChange is what ApplyCredentialSecret did.
type SecretChange string

// Outcomes of ApplyCredentialSecret.
const (
	SecretCreated   SecretChange = "créé"
	SecretUpdated   SecretChange = "mis à jour"
	SecretUnchanged SecretChange = "inchangé"
)

// ApplyCredentialSecret makes the Secret ns/name hold exactly data with type
// typ, creating the namespace if needed. Unlike EnsureSecret it overwrites
// an existing Secret whose content differs: it is meant only for
// credentials that come from outside the cluster (registry password, DNS
// API key) and must follow their rotation. A Secret of another type is
// replaced (the type is immutable).
func (c *Client) ApplyCredentialSecret(ctx context.Context, ns, name string, typ corev1.SecretType, data map[string][]byte) (SecretChange, error) {
	if err := c.EnsureNamespace(ctx, ns); err != nil {
		return "", err
	}
	secrets := c.Typed.CoreV1().Secrets(ns)
	want := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Type: typ, Data: data}
	existing, err := secrets.Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		if _, err := secrets.Create(ctx, want, metav1.CreateOptions{}); err != nil {
			return "", fmt.Errorf("create secret %s/%s: %w", ns, name, err)
		}
		return SecretCreated, nil
	case err != nil:
		return "", fmt.Errorf("get secret %s/%s: %w", ns, name, err)
	}
	if existing.Type != typ {
		// The type of a Secret is immutable: delete then create. Between the
		// two calls the Secret is briefly absent; its users (Flux source
		// pulls, kubelet image pulls) retry, and a failed create is reported
		// so that a re-run recreates it.
		if err := secrets.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return "", fmt.Errorf("delete secret %s/%s: %w", ns, name, err)
		}
		if _, err := secrets.Create(ctx, want, metav1.CreateOptions{}); err != nil {
			return "", fmt.Errorf("create secret %s/%s: %w", ns, name, err)
		}
		return SecretUpdated, nil
	}
	if maps.EqualFunc(existing.Data, data, bytes.Equal) {
		return SecretUnchanged, nil
	}
	existing.Data = data
	existing.StringData = nil
	if _, err := secrets.Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
		return "", fmt.Errorf("update secret %s/%s: %w", ns, name, err)
	}
	return SecretUpdated, nil
}

// ServiceLoadBalancerIP finds the Service matching the label selector in
// any namespace and returns the first IP of status.loadBalancer.ingress
// ("" while pending); found is false when no Service matches.
func (c *Client) ServiceLoadBalancerIP(ctx context.Context, selector string) (found bool, ip string, err error) {
	list, err := c.Typed.CoreV1().Services("").List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return false, "", fmt.Errorf("lecture des Services (%s) : %w", selector, err)
	}
	if len(list.Items) == 0 {
		return false, "", nil
	}
	for _, in := range list.Items[0].Status.LoadBalancer.Ingress {
		if in.IP != "" {
			return true, in.IP, nil
		}
	}
	return true, "", nil
}
