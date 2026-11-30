// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package flux installs Flux from an embedded, pinned manifest, points it at
// the platform OCI artifact and waits for the reconciliation to settle.
package flux

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"time"

	"jazo.ai/platform/internal/kube"
)

// Version is the pinned Flux release.
const Version = "v2.10.0"

// ManifestSHA256 is the hex sha256 of the embedded install manifest.
const ManifestSHA256 = "a8c838ccd9be5d30eba9df87cd229b7c4eb80c0049fba1bc3b9840829f267f28"

const (
	fluxNamespace   = "flux-system"
	controllersWait = 3 * time.Minute
)

var fluxControllers = []string{
	"source-controller", "kustomize-controller", "helm-controller", "notification-controller",
}

//go:embed manifests/install-v2.10.0.yaml
var installManifest []byte

// Install applies the embedded Flux manifest and waits for the controllers.
func Install(ctx context.Context, c *kube.Client, out io.Writer) error {
	_, _ = fmt.Fprintf(out, "Installation de Flux %s…\n", Version)
	if _, err := c.ApplyYAML(ctx, installManifest); err != nil {
		return fmt.Errorf("installation de Flux : %w", err)
	}
	if err := c.WaitDeploymentsAvailable(ctx, fluxNamespace, fluxControllers, controllersWait); err != nil {
		return fmt.Errorf("les contrôleurs Flux ne sont pas prêts : %w", err)
	}
	_, _ = fmt.Fprintln(out, "Flux prêt")
	return nil
}
