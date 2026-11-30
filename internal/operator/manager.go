// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package operator builds the controller-runtime manager of the JAZO operator.
package operator

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/keycloak"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator/apikey"
	"jazo.ai/platform/internal/operator/chat"
	"jazo.ai/platform/internal/operator/common"
	"jazo.ai/platform/internal/operator/modeldeployment"
	"jazo.ai/platform/internal/operator/platformmcp"
	"jazo.ai/platform/internal/operator/tenant"
	"jazo.ai/platform/internal/promql"
)

// SyncPeriod is how often every watched object is reconciled again even without a change.
const SyncPeriod = 10 * time.Minute

// Options configures the manager and the dependencies handed to the reconcilers.
type Options struct {
	// MetricsAddr and ProbeAddr are the bind addresses of the metrics and health probe servers.
	MetricsAddr, ProbeAddr string

	LiteLLM    litellm.AdminAPI
	Keycloak   keycloak.AdminAPI
	Prometheus promql.API

	// Clock returns the current time; nil means time.Now.
	Clock func() time.Time
	// DefaultRuntime is the runtime of a ModelDeployment that does not set one.
	DefaultRuntime v1alpha1.Runtime
	// ClusterVars are the cluster variables (ConfigMap jazo-cluster-vars) substituted in generated manifests.
	// JAZO_ALLOW_INTERNET = "true" lets a ModelDeployment download its model.
	ClusterVars map[string]string
	// Catalog holds the models a ModelDeployment may name (platform-core/models/catalog.yaml).
	Catalog catalog.Catalog
	// Images are the images of the model workloads; empty fields mean the pinned defaults.
	Images Images
	// HasKAI reports whether the KAI Scheduler Queue API is served; nil detects
	// it with the manager's RESTMapper on every reconcile.
	HasKAI func() bool
	// RetryAfter is the requeue delay while LiteLLM or Keycloak is unavailable;
	// zero means DefaultRetryAfter.
	RetryAfter time.Duration
	// QuotaInterval is how often the token quota of a Ready tenant is evaluated;
	// zero means DefaultQuotaInterval.
	QuotaInterval time.Duration
	// MCPToken is the bearer token of the read-only MCP server jazo-platform
	// (Secret jazo-product/jazo-platform-mcp); empty disables the server and
	// the jazo-platform tool server of Open WebUI.
	MCPToken string
	// MCPAddr is the bind address of the MCP server; empty means platformmcp.DefaultAddr.
	MCPAddr string
	// Version is the operator version reported by the MCP server.
	Version string
	// SimulatedGPUShare is the GPU share counted for each ready replica of a
	// model without GPU (jazo_modeldeployment_gpu_allocated), so that the cost
	// views have data on a cluster without GPU; 0 counts nothing.
	SimulatedGPUShare float64
	// APIServiceAccount is "<namespace>/<name>" of the ServiceAccount of
	// jazo-api (flag --api-service-account): each tenant namespace gets a Role
	// letting it `get` the Secrets there, to read the key it has just created.
	// Empty: nothing is granted.
	APIServiceAccount string
}

// Images are the container images of the model workloads.
type Images = modeldeployment.Images

// allowInternetVar is the cluster variable allowing downloads from the Internet.
const allowInternetVar = "JAZO_ALLOW_INTERNET"

// DefaultRetryAfter is the requeue delay while an external service is unavailable.
const DefaultRetryAfter = tenant.DefaultRetryAfter

// DefaultQuotaInterval is how often the monthly token quota is evaluated.
const DefaultQuotaInterval = tenant.DefaultQuotaInterval

// FieldManager is the server-side apply field manager and event source of the operator.
const FieldManager = common.FieldManager

// NewScheme returns the client-go scheme extended with the jazo.ai/v1alpha1 types.
func NewScheme() (*runtime.Scheme, error) {
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		return nil, err
	}
	if err := v1alpha1.AddToScheme(s); err != nil {
		return nil, err
	}
	return s, nil
}

// NewManager builds the operator manager: no leader election (single replica),
// health and readiness probes, and the reconcilers.
func NewManager(cfg *rest.Config, o Options) (manager.Manager, error) {
	if o.LiteLLM == nil || o.Keycloak == nil || o.Prometheus == nil {
		return nil, errors.New("operator: LiteLLM, Keycloak and Prometheus clients are required")
	}
	apiAccount, err := tenant.ParseServiceAccount(o.APIServiceAccount)
	if err != nil {
		return nil, err
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.RetryAfter <= 0 {
		o.RetryAfter = DefaultRetryAfter
	}
	if o.QuotaInterval <= 0 {
		o.QuotaInterval = DefaultQuotaInterval
	}
	scheme, err := NewScheme()
	if err != nil {
		return nil, fmt.Errorf("build scheme: %w", err)
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: o.MetricsAddr},
		HealthProbeBindAddress: o.ProbeAddr,
		LeaderElection:         false,
		Cache: cache.Options{
			SyncPeriod: ptr.To(SyncPeriod),
			// The chat reconciler reads one ConfigMap of jazo-chat: never
			// cache the ConfigMaps of the whole cluster (Grafana dashboards).
			ByObject: map[client.Object]cache.ByObject{
				&corev1.ConfigMap{}: {Namespaces: map[string]cache.Config{chat.Namespace: {}}},
			},
		},
		// Controller names are checked for uniqueness process-wide. The operator
		// builds a single manager, but the test suite builds one per test.
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
	})
	if err != nil {
		return nil, fmt.Errorf("create manager: %w", err)
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return nil, fmt.Errorf("add health check: %w", err)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return nil, fmt.Errorf("add ready check: %w", err)
	}
	if err := registerReconcilers(mgr, o, apiAccount); err != nil {
		return nil, err
	}
	if o.MCPToken != "" {
		if err := mgr.Add(platformMCP(mgr, o)); err != nil {
			return nil, fmt.Errorf("add MCP server: %w", err)
		}
	} else {
		mgr.GetLogger().Info("MCP server jazo-platform disabled: no token")
	}
	return mgr, nil
}

// registerReconcilers wires the reconcilers into mgr: Tenant (with its token
// quota), ApiKey, ModelDeployment and the chat connection.
func registerReconcilers(mgr manager.Manager, o Options, apiAccount *tenant.ServiceAccountRef) error {
	hasKAI := o.HasKAI
	if hasKAI == nil {
		hasKAI = tenant.KAIDetector(mgr.GetRESTMapper())
	}
	tr := &tenant.Reconciler{
		Client:        mgr.GetClient(),
		LiteLLM:       o.LiteLLM,
		Keycloak:      o.Keycloak,
		HasKAI:        hasKAI,
		Recorder:      mgr.GetEventRecorder(FieldManager),
		RetryAfter:    o.RetryAfter,
		Prometheus:    o.Prometheus,
		Clock:         o.Clock,
		QuotaInterval: o.QuotaInterval,

		APIServiceAccount: apiAccount,
	}
	if err := tr.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("register Tenant reconciler: %w", err)
	}
	ar := &apikey.Reconciler{
		Client:     mgr.GetClient(),
		APIReader:  mgr.GetAPIReader(),
		LiteLLM:    o.LiteLLM,
		Recorder:   mgr.GetEventRecorder(FieldManager),
		Clock:      o.Clock,
		RetryAfter: o.RetryAfter,
	}
	if err := ar.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("register ApiKey reconciler: %w", err)
	}
	mr := &modeldeployment.Reconciler{
		Client:            mgr.GetClient(),
		APIReader:         mgr.GetAPIReader(),
		LiteLLM:           o.LiteLLM,
		Catalog:           o.Catalog,
		DefaultRuntime:    o.DefaultRuntime,
		AllowInternet:     o.ClusterVars[allowInternetVar] == "true",
		Images:            o.Images,
		Recorder:          mgr.GetEventRecorder(FieldManager),
		RetryAfter:        o.RetryAfter,
		HasKAI:            hasKAI,
		SimulatedGPUShare: o.SimulatedGPUShare,
	}
	if err := mr.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("register ModelDeployment reconciler: %w", err)
	}
	cr := &chat.Reconciler{
		Client:        mgr.GetClient(),
		Catalog:       o.Catalog,
		Recorder:      mgr.GetEventRecorder(FieldManager),
		RetryAfter:    o.RetryAfter,
		PlatformToken: o.MCPToken,
	}
	if err := cr.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("register chat connection reconciler: %w", err)
	}
	return nil
}

// platformMCP builds the read-only MCP server jazo-platform on the manager's
// cache; LiteLLM health is reported when the client offers it.
func platformMCP(mgr manager.Manager, o Options) *platformmcp.Server {
	s := &platformmcp.Server{
		Reader:  mgr.GetClient(),
		Token:   o.MCPToken,
		Addr:    o.MCPAddr,
		Clock:   o.Clock,
		Version: o.Version,
		Log:     mgr.GetLogger().WithName("platformmcp"),
	}
	if h, ok := o.LiteLLM.(interface{ Health(context.Context) error }); ok {
		s.LiteLLMHealth = h.Health
	}
	return s
}
