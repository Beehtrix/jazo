// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Command jazo-api is the REST API of JAZO (ADR 0011; AGPL-3.0 like the rest, ADR 0015).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"

	"jazo.ai/platform/internal/api"
	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/api/ui"
	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/promql"
)

// backendTimeout bounds one call to Loki or Prometheus, below the 45 s of the
// route.
const backendTimeout = 15 * time.Second

// version is set at link time (-X main.version=…).
var version = "dev"

// options are the command-line options of jazo-api; registerFlags declares
// them on flag.CommandLine. The list is closed (test/policy and flags_test.go):
// none disables or replaces the verification of tokens (D42).
type options struct {
	bind, issuer, jwks, audience, authorized, lokiURL, promURL, currency, catalogF, grafanaURL *string
}

func registerFlags() options {
	return options{
		bind:       flag.String("bind-address", ":8080", "address the API listens on"),
		issuer:     flag.String("issuer-url", "", "OIDC issuer of the tokens (Keycloak realm URL)"),
		jwks:       flag.String("jwks-url", "", "URL of the signing keys of the issuer"),
		audience:   flag.String("audience", "jazo-api", "audience the tokens must carry"),
		authorized: flag.String("authorized-party", "jazo-console", "client the tokens must have been issued to (azp)"),
		lokiURL:    flag.String("loki-url", "", "Loki base URL (audit log)"),
		promURL:    flag.String("prometheus-url", "", "Prometheus base URL (metrics)"),
		currency:   flag.String("cost-currency", config.DefaultCostCurrency, "ISO 4217 code of the amounts of the metrics routes (cost.currency)"),
		catalogF:   flag.String("catalog-file", "/etc/jazo/catalog.yaml", "model catalogue file"),
		grafanaURL: flag.String("grafana-url", "", "https address of Grafana, framed by the console"),
	}
}

func main() {
	o := registerFlags()
	bind, issuer, jwks, audience, authorized := o.bind, o.issuer, o.jwks, o.audience, o.authorized
	lokiURL, promURL, currency, catalogF, grafanaURL := o.lokiURL, o.promURL, o.currency, o.catalogF, o.grafanaURL
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := config.ValidCurrency(*currency); err != nil {
		log.Error("jazo-api cannot start: invalid --cost-currency", "error", err)
		fmt.Fprintf(os.Stderr, "jazo-api: option --cost-currency : %v\n", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	// Fail closed: without a verifier the API does not start (no fallback to
	// refusing everything, and never to an unauthenticated mode). The signing
	// keys are read lazily, so a Keycloak that is still down does not prevent
	// the start: tokens are refused (401) until it answers.
	verifier, err := auth.NewOIDCVerifier(ctx, *issuer, *jwks, *audience, *authorized)
	if err != nil {
		log.Error("jazo-api cannot start: invalid verifier configuration", "error", err)
		fmt.Fprintf(os.Stderr, "jazo-api: %v\n", err)
		os.Exit(2)
	}
	// The catalogue is the file the operator and the CLI read (the same
	// platform-core/models/catalog.yaml, mounted from a ConfigMap): without it
	// the API cannot tell a deployable model from a gated or unknown one.
	cat, err := catalog.LoadFile(*catalogF)
	if err != nil {
		log.Error("jazo-api cannot start: model catalogue", "error", err)
		fmt.Fprintf(os.Stderr, "jazo-api: %v\n", err)
		os.Exit(2)
	}
	// The console is served when it was embedded (make build); its origins
	// are checked before they enter the Content-Security-Policy.
	fsys, embedded := ui.Embedded()
	console, err := consoleHandler(fsys, embedded, ui.Config{
		Issuer: *issuer, ClientID: *authorized, GrafanaURL: *grafanaURL, Version: version,
	})
	if err != nil {
		log.Error("jazo-api cannot start: console", "error", err)
		fmt.Fprintf(os.Stderr, "jazo-api: console : %v\n", err)
		os.Exit(2)
	}
	if console == nil {
		log.Warn("console not embedded (make build): only /api/v1 and /healthz are served")
	}
	// In-cluster configuration (or --kubeconfig / $KUBECONFIG for a developer).
	// Building the client makes no call: a Kubernetes API that is briefly
	// unreachable at start only fails the requests that need it (503).
	cfg := ctrl.GetConfigOrDie()
	cfg.Timeout = 20 * time.Second
	pc, err := product.NewFromConfig(cfg, product.WithFieldManager(product.APIFieldManager))
	if err != nil {
		log.Error("jazo-api cannot start: Kubernetes client", "error", err)
		fmt.Fprintf(os.Stderr, "jazo-api: %v\n", err)
		os.Exit(2)
	}
	log.Info("starting jazo-api", "version", version, "bind", *bind,
		"issuer", *issuer, "jwks", *jwks, "audience", *audience, "authorizedParty", *authorized,
		"loki", *lokiURL, "prometheus", *promURL, "catalogFile", *catalogF, "costCurrency", *currency,
		"grafana", *grafanaURL, "console", console != nil)

	srv := &http.Server{
		Addr: *bind,
		Handler: api.NewHandler(api.Options{
			Verifier: verifier,
			Product:  pc,
			// Reads only: the code of the API never writes or erases in the
			// journal (D30: the CLI does).
			Audit:    &audit.Client{BaseURL: *lokiURL, HTTP: &http.Client{Timeout: backendTimeout}},
			Metrics:  &promql.Client{BaseURL: *promURL, HTTP: &http.Client{Timeout: backendTimeout}},
			Catalog:  cat,
			Version:  version,
			Currency: *currency,
			Log:      log,
			UI:       console,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      60 * time.Second,
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()

	select {
	case err := <-errc:
		log.Error("server stopped", "error", err)
		os.Exit(1)
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("shutdown", "error", err)
		os.Exit(1)
	}
	log.Info("jazo-api stopped")
}

// consoleHandler returns the handler of the embedded console, or nil when the
// console was not embedded (a checkout where it was never built): jazo-api
// then answers a JSON 404 outside /api/v1, as in J3b.
func consoleHandler(fsys fs.FS, embedded bool, cfg ui.Config) (http.Handler, error) {
	if !embedded {
		return nil, nil
	}
	return ui.Handler(fsys, cfg)
}
