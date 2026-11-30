// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package testutil runs the operator against envtest (a real API server and
// etcd, no kubelet) with in-memory fakes of LiteLLM, Keycloak and Prometheus.
package testutil

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/operator"
)

// startTimeout bounds the wait for the manager to start.
const startTimeout = 30 * time.Second

// ClockStart is the initial time of the fake clock of every Env.
var ClockStart = time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

// Env is a running envtest API server with the operator manager and its fakes.
type Env struct {
	// Client talks to the API server directly (no cache).
	Client client.Client
	Config *rest.Config

	LiteLLM    *FakeLiteLLM
	Keycloak   *FakeKeycloak
	Prometheus *FakePrometheus
	Clock      *FakeClock
	// Journal records the LiteLLM and Keycloak calls in a single order.
	Journal *Journal

	// ProbeAddr is the host:port of the manager health probe server.
	ProbeAddr string
}

// repoRoot returns the root of the repository.
func repoRoot(t testing.TB) string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("testutil: cannot locate the source directory")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// crdDirs returns the CRD directories loaded into envtest: the product CRDs and
// the third-party CRDs vendored for the tests.
func crdDirs(t testing.TB) []string {
	root := repoRoot(t)
	return []string{
		filepath.Join(root, "platform-core", "product", "crds"),
		filepath.Join(root, "internal", "operator", "testutil", "crds"),
	}
}

// retryAfter is the requeue delay of the reconcilers under test while a fake is
// down, short so that recovery is observed well within the test timeouts.
const retryAfter = 500 * time.Millisecond

// Option adjusts the operator options of an Env before the manager is built.
type Option func(*operator.Options)

// Start launches envtest and the operator manager wired to fresh fakes and to
// the committed model catalogue (platform-core/models/catalog.yaml). It
// skips the test when KUBEBUILDER_ASSETS is unset (run `make test-operator`)
// and fails it when the variable is set but the binaries cannot start.
// opts adjust the operator options. Everything is stopped in t.Cleanup.
func Start(t testing.TB, opts ...Option) *Env {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset: run `make test-operator` to fetch the envtest binaries")
	}
	setLogger()

	te := &envtest.Environment{
		CRDDirectoryPaths:     crdDirs(t),
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := startControlPlane(te)
	if err != nil {
		t.Fatalf("start envtest (KUBEBUILDER_ASSETS=%s): %v", os.Getenv("KUBEBUILDER_ASSETS"), err)
	}
	t.Cleanup(func() {
		if err := te.Stop(); err != nil {
			t.Errorf("stop envtest: %v", err)
		}
	})

	env := &Env{
		Config:     cfg,
		LiteLLM:    NewFakeLiteLLM(),
		Keycloak:   NewFakeKeycloak(),
		Prometheus: NewFakePrometheus(),
		Clock:      NewFakeClock(ClockStart),
		Journal:    NewJournal(),
		ProbeAddr:  freeAddr(t),
	}
	env.LiteLLM.UseJournal(env.Journal)
	env.LiteLLM.UseClock(env.Clock.Now)
	env.Keycloak.UseJournal(env.Journal)
	cat, err := catalog.LoadFile(filepath.Join(repoRoot(t), "platform-core", "models", "catalog.yaml"))
	if err != nil {
		t.Fatalf("load model catalogue: %v", err)
	}
	o := operator.Options{
		MetricsAddr:    "127.0.0.1:0",
		ProbeAddr:      env.ProbeAddr,
		LiteLLM:        env.LiteLLM,
		Keycloak:       env.Keycloak,
		Prometheus:     env.Prometheus,
		Clock:          env.Clock.Now,
		DefaultRuntime: v1alpha1.RuntimeLlamaCPP,
		ClusterVars:    map[string]string{},
		Catalog:        cat,
		RetryAfter:     retryAfter,
		QuotaInterval:  retryAfter,
	}
	for _, opt := range opts {
		opt(&o)
	}
	mgr, err := operator.NewManager(cfg, o)
	if err != nil {
		t.Fatalf("build manager: %v", err)
	}
	env.Client, err = client.New(cfg, client.Options{Scheme: mgr.GetScheme()})
	if err != nil {
		t.Fatalf("build client: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	stopped := false // the manager returned during start and its error was already reported
	// Registered after te.Stop, so it runs first: the manager stops before the API server.
	t.Cleanup(func() {
		cancel()
		if stopped {
			return
		}
		if err := <-done; err != nil {
			t.Errorf("manager: %v", err)
		}
	})

	select {
	case <-mgr.Elected():
	case err := <-done:
		stopped = true
		t.Fatalf("manager stopped during start: %v", err)
	case <-time.After(startTimeout):
		t.Fatalf("manager not started within %s", startTimeout)
	}
	return env
}

// startControlPlane starts te. envtest.Start can fail after etcd and
// kube-apiserver are up (CRD installation, default namespace wait) without
// stopping them, so a failed start is stopped here.
func startControlPlane(te *envtest.Environment) (*rest.Config, error) {
	cfg, err := te.Start()
	if err != nil {
		if stopErr := te.Stop(); stopErr != nil {
			return nil, fmt.Errorf("%w (stopping the partial control plane: %v)", err, stopErr)
		}
		return nil, err
	}
	return cfg, nil
}

// setLogger discards the controller-runtime logs, or writes them to stderr
// with a development zap logger when JAZO_TEST_LOG=1 (debugging a test).
func setLogger() {
	if os.Getenv("JAZO_TEST_LOG") == "1" {
		ctrl.SetLogger(zap.New(zap.UseDevMode(true), zap.WriteTo(os.Stderr)))
		return
	}
	ctrl.SetLogger(logr.Discard())
}

// freeAddr returns a loopback address with a port that was free a moment ago.
func freeAddr(t testing.TB) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pick a free port: %v", err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}
	return addr
}

// FreeAddr returns a loopback address with a port that was free a moment
// ago, for a server of the manager under test (for example the MCP server).
func FreeAddr(t testing.TB) string { return freeAddr(t) }
