// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package testutil

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// invalidCRD is read by envtest (kind, group and names.kind are set) but
// rejected by the API server: the name does not match <plural>.<group> and
// there are no versions.
const invalidCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: broken.example.com
spec:
  group: example.com
  scope: Namespaced
  names: {kind: Widget, plural: widgets}
`

func TestStartControlPlaneStopsItOnCRDFailure(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset: run `make test-operator` to fetch the envtest binaries")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "broken.yaml"), []byte(invalidCRD), 0o600); err != nil {
		t.Fatal(err)
	}
	te := &envtest.Environment{CRDDirectoryPaths: []string{dir}, ErrorIfCRDPathMissing: true}
	t.Cleanup(func() { _ = te.Stop() }) // safety net if the code under test leaks

	if _, err := startControlPlane(te); err == nil {
		t.Fatal("startControlPlane accepted an invalid CRD")
	}
	api := te.ControlPlane.APIServer
	if api == nil || api.Port == "" {
		t.Fatal("the API server never started: the test does not exercise a partial start")
	}
	addr := net.JoinHostPort(api.Address, api.Port)
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		_ = c.Close()
		t.Fatalf("API server still listening on %s after a failed start", addr)
	}
}
