// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"jazo.ai/platform/internal/apiimage"
	"jazo.ai/platform/internal/artifact"
	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/execx"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/k3d"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/opimage"
	"jazo.ai/platform/internal/preflight"
	"jazo.ai/platform/internal/secrets"
)

// RealDeps wires the production collaborators for cfg, printing to out.
func RealDeps(cfg *config.Config, out io.Writer) Deps {
	runner := execx.NewRunner()
	return Deps{
		Preflight: func(ctx context.Context) ([]preflight.Result, bool) {
			return preflight.RunAll(ctx, preflight.Checks(cfg, runner, net.Listen))
		},
		K3d: &k3d.Client{R: runner},
		NewKube: func(kubeconfig string) (kubeAPI, error) {
			c, err := kube.NewClient(kubeconfig)
			if err != nil {
				return nil, err
			}
			return kubeClient{c}, nil
		},
		Push:           artifact.Push,
		PushImage:      opimage.Push,
		OperatorBinary: opimage.Binary,
		APIBinary:      apiimage.Binary,
		Flux:           realFlux{},
		LiteLLM: func(baseURL, key string, caPEM []byte) (litellmAPI, error) {
			hc, err := HTTPClientWithCA(caPEM)
			if err != nil {
				return nil, err
			}
			return &litellm.Client{BaseURL: baseURL, Key: key, HTTP: hc}, nil
		},
		Now: time.Now,
		Out: out,
	}
}

// HTTPClientWithCA returns an HTTP client trusting only the given PEM CA,
// or the system roots when caPEM is empty (cloud with Let's Encrypt prod).
func HTTPClientWithCA(caPEM []byte) (*http.Client, error) {
	if len(caPEM) == 0 {
		return &http.Client{
			Timeout:   60 * time.Second,
			Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
		}, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("certificat CA invalide (PEM attendu)")
	}
	return &http.Client{
		Timeout:   60 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
	}, nil
}

// kubeClient adapts *kube.Client to kubeAPI.
type kubeClient struct{ *kube.Client }

func (k kubeClient) EnsureSecrets(ctx context.Context) (*secrets.ClusterSecrets, error) {
	gen, err := secrets.Generate()
	if err != nil {
		return nil, err
	}
	return secrets.Ensure(ctx, k.Client, gen)
}

// realFlux calls the flux package; it only accepts the kubeAPI built by RealDeps.
type realFlux struct{}

var errNotKubeClient = errors.New("installer: flux requires the client built by RealDeps")

func raw(k kubeAPI) (*kube.Client, error) {
	c, ok := k.(kubeClient)
	if !ok {
		return nil, errNotKubeClient
	}
	return c.Client, nil
}

func (realFlux) Install(ctx context.Context, k kubeAPI, out io.Writer) error {
	c, err := raw(k)
	if err != nil {
		return err
	}
	return flux.Install(ctx, c, out)
}

func (realFlux) Bootstrap(ctx context.Context, k kubeAPI, s flux.Source) error {
	c, err := raw(k)
	if err != nil {
		return err
	}
	return flux.Bootstrap(ctx, c, s)
}

func (realFlux) WaitReady(ctx context.Context, k kubeAPI, o flux.WaitOptions) error {
	c, err := raw(k)
	if err != nil {
		return err
	}
	return flux.WaitReady(ctx, c, o)
}
