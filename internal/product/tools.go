// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package product

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/internal/chattools"
	"jazo.ai/platform/internal/secrets"
)

// managedBy labels the objects written by the CLI.
var managedBy = map[string]string{"app.kubernetes.io/managed-by": "jazo"}

// ToolServers returns the tool servers of the ConfigMap jazo-chat/chat-tool-servers
// (none when it does not exist yet).
func (c *Client) ToolServers(ctx context.Context) ([]chattools.Server, error) {
	var cm corev1.ConfigMap
	err := c.C.Get(ctx, client.ObjectKey{Namespace: chattools.Namespace, Name: chattools.ConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return chattools.Parse(cm.Data[chattools.ConfigMapKey])
}

// SaveToolServers writes servers into the ConfigMap, creating it if needed.
func (c *Client) SaveToolServers(ctx context.Context, servers []chattools.Server) error {
	data, err := chattools.Marshal(servers)
	if err != nil {
		return err
	}
	var cm corev1.ConfigMap
	err = c.C.Get(ctx, client.ObjectKey{Namespace: chattools.Namespace, Name: chattools.ConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		cm = corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: chattools.Namespace, Name: chattools.ConfigMap, Labels: managedBy},
			Data:       map[string]string{chattools.ConfigMapKey: data},
		}
		return c.C.Create(ctx, &cm)
	}
	if err != nil {
		return err
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	cm.Data[chattools.ConfigMapKey] = data
	return c.C.Update(ctx, &cm)
}

// ToolTokens reports which tool servers have a non-empty token in the
// Secret jazo-chat/chat-tool-tokens. The values never leave this function.
func (c *Client) ToolTokens(ctx context.Context) (map[string]bool, error) {
	var s corev1.Secret
	err := c.C.Get(ctx, client.ObjectKey{Namespace: chattools.Namespace, Name: chattools.TokensSecret}, &s)
	if apierrors.IsNotFound(err) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for k, v := range s.Data {
		out[k] = len(v) > 0
	}
	return out, nil
}

// PlatformTokenSet reports whether the operator has the token of its MCP
// server (Secret jazo-product/jazo-platform-mcp, key token); never its value.
func (c *Client) PlatformTokenSet(ctx context.Context) (bool, error) {
	var s corev1.Secret
	err := c.C.Get(ctx, client.ObjectKey{Namespace: secrets.ProductNamespace, Name: secrets.PlatformMCPSecret}, &s)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(s.Data["token"]) > 0, nil
}

// SetToolToken stores the token of the tool server name, creating the Secret if needed.
func (c *Client) SetToolToken(ctx context.Context, name string, token []byte) error {
	var s corev1.Secret
	err := c.C.Get(ctx, client.ObjectKey{Namespace: chattools.Namespace, Name: chattools.TokensSecret}, &s)
	if apierrors.IsNotFound(err) {
		s = corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: chattools.Namespace, Name: chattools.TokensSecret, Labels: managedBy},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{name: token},
		}
		if err := c.C.Create(ctx, &s); err != nil {
			return fmt.Errorf("create secret %s/%s: %w", chattools.Namespace, chattools.TokensSecret, err)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if s.Data == nil {
		s.Data = map[string][]byte{}
	}
	s.Data[name] = token
	if err := c.C.Update(ctx, &s); err != nil {
		return fmt.Errorf("update secret %s/%s: %w", chattools.Namespace, chattools.TokensSecret, err)
	}
	return nil
}

// DeleteToolTokens removes the token keys of the tool server name
// (chattools.OwnsTokenKey) except keep ("" keeps none).
func (c *Client) DeleteToolTokens(ctx context.Context, name, keep string) error {
	var s corev1.Secret
	err := c.C.Get(ctx, client.ObjectKey{Namespace: chattools.Namespace, Name: chattools.TokensSecret}, &s)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	changed := false
	for k := range s.Data {
		if k != keep && chattools.OwnsTokenKey(name, k) {
			delete(s.Data, k)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := c.C.Update(ctx, &s); err != nil {
		return fmt.Errorf("update secret %s/%s: %w", chattools.Namespace, chattools.TokensSecret, err)
	}
	return nil
}
