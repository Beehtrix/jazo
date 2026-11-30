// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"errors"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NodeArchitecture returns the CPU architecture (status.nodeInfo.architecture,
// e.g. "arm64") of the first node of the cluster.
func (c *Client) NodeArchitecture(ctx context.Context) (string, error) {
	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	nodes, err := c.Typed.CoreV1().Nodes().List(lctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("lecture des nœuds du cluster : %w", err)
	}
	if len(nodes.Items) == 0 {
		return "", errors.New("aucun nœud dans le cluster : architecture inconnue")
	}
	arch := nodes.Items[0].Status.NodeInfo.Architecture
	if arch == "" {
		return "", fmt.Errorf("architecture du nœud %s non renseignée", nodes.Items[0].Name)
	}
	return arch, nil
}
