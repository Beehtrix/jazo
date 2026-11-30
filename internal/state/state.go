// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package state persists per-cluster information under the local JAZO home.
package state

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"jazo.ai/platform/internal/config"
)

const stateFile = "cluster.yaml"

// Cluster is the recorded state of an installed cluster.
type Cluster struct {
	Name    string `yaml:"name"`
	Profile string `yaml:"profile"`
	Domain  string `yaml:"domain"`
	// Registry is the registry the platform is pulled from (host[/path]),
	// without credentials.
	Registry   string `yaml:"registry,omitempty"`
	Kubeconfig string `yaml:"kubeconfig"`
	// CACertPath is the CA to trust for the endpoints; empty when the
	// system roots suffice (cloud, Let's Encrypt prod).
	CACertPath          string            `yaml:"caCertPath"`
	AdminKeyPath        string            `yaml:"adminKeyPath"`
	Endpoints           map[string]string `yaml:"endpoints"`
	PlatformCoreVersion string            `yaml:"platformCoreVersion"`
	InstalledAt         time.Time         `yaml:"installedAt"`
	InstallSeconds      float64           `yaml:"installSeconds"`
	// Tenant is the Tenant owning the admin key ("default"); empty in the
	// state of a J1 install, which predates the Tenant resource.
	Tenant string `yaml:"tenant,omitempty"`
	// Config is the configuration of the install, reused by jazo upgrade;
	// absent from states written before jazo upgrade.
	Config *config.Config `yaml:"config,omitempty"`
	// Upgrades is the history of jazo upgrade, oldest first.
	Upgrades []UpgradeRecord `yaml:"upgrades,omitempty"`
}

// UpgradeRecord is one successful jazo upgrade. From and To are the
// revisions applied by Flux (<tag>@sha256:<digest>); From is empty when it
// could not be read.
type UpgradeRecord struct {
	From     string        `yaml:"from"`
	To       string        `yaml:"to"`
	At       time.Time     `yaml:"at"`
	Duration time.Duration `yaml:"duration"`
}

// Dir returns the state directory of the named cluster: $JAZO_HOME or ~/.jazo,
// then clusters/<name>.
func Dir(name string) string {
	home := os.Getenv("JAZO_HOME")
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(h, ".jazo")
		} else {
			home = ".jazo"
		}
	}
	return filepath.Join(home, "clusters", name)
}

// Save writes cluster.yaml (0600) in the cluster state directory (0700).
func Save(c *Cluster) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	dir := Dir(c.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	return WriteSecretFile(filepath.Join(dir, stateFile), data)
}

// Load reads the state of the named cluster.
func Load(name string) (*Cluster, error) {
	path := filepath.Join(Dir(name), stateFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var c Cluster
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &c, nil
}

// WriteSecretFile writes data with mode 0600, creating the parent directory
// with mode 0700 and tightening the mode of an existing file.
func WriteSecretFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	return nil
}
