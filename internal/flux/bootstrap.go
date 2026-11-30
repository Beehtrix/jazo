// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package flux

import (
	"bytes"
	"context"
	"fmt"
	"text/template"

	"jazo.ai/platform/internal/kube"
)

// Source describes the OCI artifact Flux reconciles from.
type Source struct {
	URL      string // e.g. oci://k3d-jazo-registry:5000/jazo/platform-core
	Tag      string
	Insecure bool
	Path     string // e.g. ./clusters/local
	// SecretRef, when set, names the dockerconfigjson Secret of flux-system
	// holding the registry credentials (private cloud registry).
	SecretRef string
	// RequestedAt, when set, is written to the reconcile.fluxcd.io/requestedAt
	// annotation of the OCIRepository (RFC 3339): a new value makes
	// source-controller re-resolve the tag at once instead of at its next
	// interval, so a re-pushed tag is picked up promptly.
	RequestedAt string
}

const bootstrapTemplate = `apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: jazo-platform-core
  namespace: flux-system
{{- if .RequestedAt }}
  annotations:
    reconcile.fluxcd.io/requestedAt: {{ printf "%q" .RequestedAt }}
{{- end }}
spec:
  interval: 1m
  url: {{ .URL }}
  ref:
    tag: {{ printf "%q" .Tag }}
  insecure: {{ .Insecure }}
{{- if .SecretRef }}
  secretRef:
    name: {{ .SecretRef }}
{{- end }}
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: jazo-root
  namespace: flux-system
spec:
  interval: 1m
  timeout: 10m
  prune: true
  wait: false
  path: {{ .Path }}
  sourceRef:
    kind: OCIRepository
    name: jazo-platform-core
  # The profile's Kustomizations may name cluster variables in their own spec
  # (the cloud infra-configs path carries ${JAZO_TLS_MODE}).
  postBuild:
    substituteFrom:
      - kind: ConfigMap
        name: jazo-cluster-vars
`

var bootstrapTmpl = template.Must(template.New("bootstrap").Parse(bootstrapTemplate))

// BootstrapManifests renders the OCIRepository and root Kustomization.
func BootstrapManifests(s Source) ([]byte, error) {
	var buf bytes.Buffer
	if err := bootstrapTmpl.Execute(&buf, s); err != nil {
		return nil, fmt.Errorf("rendu des manifestes de bootstrap : %w", err)
	}
	return buf.Bytes(), nil
}

// Bootstrap applies the bootstrap manifests to the cluster. With
// s.RequestedAt set, the apply also asks Flux to reconcile the source now.
func Bootstrap(ctx context.Context, c *kube.Client, s Source) error {
	manifests, err := BootstrapManifests(s)
	if err != nil {
		return err
	}
	if _, err := c.ApplyYAML(ctx, manifests); err != nil {
		return fmt.Errorf("application du bootstrap Flux : %w", err)
	}
	return nil
}
