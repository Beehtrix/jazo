// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package kube is the thin Kubernetes client used by the installer: server-side
// apply of multi-document YAML, namespace/secret/configmap helpers and
// readiness waits.
package kube

import (
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	fieldManager      = "jazo"
	defaultCRDTimeout = 60 * time.Second
	restQPS           = 50
	restBurst         = 100
)

// Client bundles the Kubernetes clients needed by the installer. The fields
// are exported so tests can inject fakes.
type Client struct {
	Dynamic   dynamic.Interface
	Typed     kubernetes.Interface
	Mapper    meta.RESTMapper
	Discovery discovery.DiscoveryInterface

	// rest is the configuration the clients were built from (port-forward);
	// nil for a client built from fakes.
	rest *rest.Config

	// crdTimeout bounds the wait for applied CRDs to become Established;
	// zero means defaultCRDTimeout.
	crdTimeout time.Duration
}

// NewClient builds a Client from a kubeconfig file.
func NewClient(kubeconfigPath string) (*Client, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig %s: %w", kubeconfigPath, err)
	}
	cfg.QPS = restQPS
	cfg.Burst = restBurst

	typed, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create typed client: %w", err)
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create dynamic client: %w", err)
	}
	disc := memory.NewMemCacheClient(typed.Discovery())
	return &Client{
		Dynamic:   dyn,
		Typed:     typed,
		Mapper:    restmapper.NewDeferredDiscoveryRESTMapper(disc),
		Discovery: disc,
		rest:      cfg,
	}, nil
}
