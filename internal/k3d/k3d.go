// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package k3d wraps the k3d binary to manage the local registry and cluster.
package k3d

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"jazo.ai/platform/internal/execx"
)

// Client drives k3d through a Runner.
type Client struct{ R execx.Runner }

// ClusterOptions configures CreateCluster.
type ClusterOptions struct {
	RegistryName        string
	HTTPPort, HTTPSPort int
}

func (c *Client) run(ctx context.Context, args ...string) (string, error) {
	stdout, stderr, err := c.R.Run(ctx, "k3d", args...)
	if err != nil {
		return "", fmt.Errorf("k3d %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr))
	}
	return stdout, nil
}

func (c *Client) listHasName(ctx context.Context, want string, args ...string) (bool, error) {
	out, err := c.run(ctx, args...)
	if err != nil {
		return false, err
	}
	var items []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		return false, fmt.Errorf("k3d %s: sortie JSON invalide: %w", strings.Join(args, " "), err)
	}
	for _, it := range items {
		if it.Name == want {
			return true, nil
		}
	}
	return false, nil
}

// RegistryExists reports whether the k3d registry called name exists (k3d prefixes it with "k3d-").
func (c *Client) RegistryExists(ctx context.Context, name string) (bool, error) {
	return c.listHasName(ctx, "k3d-"+name, "registry", "list", "-o", "json")
}

// loopback is the only host interface the registry and gateway are published on.
const loopback = "127.0.0.1"

// CreateRegistry creates a registry listening on the given host port, on loopback only.
func (c *Client) CreateRegistry(ctx context.Context, name string, port int) error {
	_, err := c.run(ctx, "registry", "create", name, "--port", loopback+":"+strconv.Itoa(port))
	return err
}

// ClusterExists reports whether the cluster called name exists.
func (c *Client) ClusterExists(ctx context.Context, name string) (bool, error) {
	return c.listHasName(ctx, name, "cluster", "list", "-o", "json")
}

// CreateCluster creates the cluster wired to the registry, without traefik,
// publishing the gateway ports on loopback only.
func (c *Client) CreateCluster(ctx context.Context, name string, o ClusterOptions) error {
	_, err := c.run(ctx, "cluster", "create", name,
		"--registry-use", RegistryInClusterHost(o.RegistryName),
		"-p", loopback+":"+strconv.Itoa(o.HTTPPort)+":80@loadbalancer",
		"-p", loopback+":"+strconv.Itoa(o.HTTPSPort)+":443@loadbalancer",
		"--k3s-arg", "--disable=traefik@server:*",
		"--wait", "--timeout", "5m")
	return err
}

// WriteKubeconfig writes the cluster kubeconfig to path with mode 0600.
func (c *Client) WriteKubeconfig(ctx context.Context, name, path string) error {
	out, err := c.run(ctx, "kubeconfig", "get", name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("création du dossier kubeconfig: %w", err)
	}
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		return fmt.Errorf("écriture du kubeconfig: %w", err)
	}
	return nil
}

// RegistryInClusterHost is the registry address as seen from inside the cluster.
func RegistryInClusterHost(name string) string { return "k3d-" + name + ":5000" }

// RegistryHostAddr is the registry address as seen from the host.
func RegistryHostAddr(port int) string { return "localhost:" + strconv.Itoa(port) }
