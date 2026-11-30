// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/state"
)

const (
	// DefaultModel is the model the api-chat check calls when Env.Model is empty.
	DefaultModel = "chat-default"
	// DefaultAuditWait is how long the audit check waits for the entry of the
	// api-chat call when Env.AuditWait is zero.
	DefaultAuditWait = 90 * time.Second
	// DefaultTenant is the tenant of the admin key when the state names none.
	DefaultTenant = "default"

	// requestTimeout bounds one request of a check, HTTP or Kubernetes.
	requestTimeout = 10 * time.Second
	// chatTimeout bounds the chat completion of the api-chat check: a model
	// on CPU may need more than requestTimeout for its first tokens.
	chatTimeout = 30 * time.Second
	// maxRedirects is the number of redirections a check follows.
	maxRedirects = 5
)

// AuditQuerier reads the audit journal; *audit.Client implements it.
type AuditQuerier interface {
	Query(ctx context.Context, f audit.Filter) ([]audit.Entry, error)
}

// Env is what the checks read the platform through. A nil Kube, a nil Audit,
// an empty AdminKey or an incomplete State make the checks that need them
// fail or skip with a correction: they never stop the run.
type Env struct {
	// State is the local state of the installation (~/.jazo/clusters/<name>).
	State *state.Cluster
	// Kube is the client of the cluster, nil when the kubeconfig is unusable;
	// KubeError then says why.
	Kube      *kube.Client
	KubeError error
	// HTTP calls the public endpoints (see HTTPClient).
	HTTP *http.Client
	// AdminKey is the content of admin.key. It is sent to the API host only
	// and never appears in a result.
	AdminKey string
	// Audit reads the audit journal.
	Audit AuditQuerier
	// Model is the model the api-chat check calls (DefaultModel when empty).
	Model string
	// AuditWait bounds the wait of the audit check (DefaultAuditWait when zero).
	AuditWait time.Duration
	// Version is the version of the jazo binary.
	Version string
	// Facts, when not nil, receives what the checks learn for the report.
	Facts *Facts
}

// Facts is what the checks learn along the way and the report repeats. It is
// safe for concurrent use: a check that overran its delay may still write.
type Facts struct {
	mu                sync.Mutex
	kubernetesVersion string
	// kubeDown is set by the kubernetes check when the API does not answer:
	// the round trip, which shares these facts, then creates nothing.
	kubeDown bool
	// temporaryTenant is the tenant the round trip asked the platform to
	// create and has not seen deleted.
	temporaryTenant string
}

// TemporaryTenant is the tenant the round trip asked the platform to create
// and has not seen deleted since; empty before, and once it is gone. A run
// that ends with one left has a cleanup to do (see Cleanup).
func (f *Facts) TemporaryTenant() string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.temporaryTenant
}

func (f *Facts) setTemporaryTenant(name string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.temporaryTenant = name
}

func (f *Facts) setKubeDown() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kubeDown = true
}

func (f *Facts) kubeIsDown() bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kubeDown
}

// KubernetesVersion is the version the kubernetes check read, empty before.
func (f *Facts) KubernetesVersion() string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kubernetesVersion
}

func (f *Facts) setKubernetesVersion(v string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kubernetesVersion = v
}

// HTTPClient builds the client of the checks: it trusts the system roots
// plus, when caCertPath is not empty, the certificates of that PEM file (the
// local authority, or the Let's Encrypt staging roots); a request lasts at
// most 10 s and follows at most 5 redirections.
func HTTPClient(caCertPath string) (*http.Client, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if caCertPath != "" {
		pem, err := os.ReadFile(caCertPath)
		if err != nil {
			return nil, fmt.Errorf("lecture de l'autorité de certification : %w", err)
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s ne contient aucun certificat PEM", caCertPath)
		}
	}
	return newHTTPClient(pool), nil
}

func newHTTPClient(roots *x509.CertPool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return &http.Client{
		Transport: tr,
		Timeout:   requestTimeout,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errTooManyRedirects
			}
			return nil
		},
	}
}

var errTooManyRedirects = errors.New("plus de 5 redirections")

// run is what the checks of one ReadChecks call share. The mutex guards the
// fields below it: the engine may abandon a check that overran its delay
// while the next one starts.
type run struct {
	env Env

	mu sync.Mutex
	// kubeDown is set by the kubernetes check when the API does not answer:
	// the checks reading the cluster are then skipped, one cause giving one
	// failure.
	kubeDown bool
	// chat is the outcome of the api-chat check, which the audit check looks
	// for in the journal.
	chat chatCall
}

type chatCall struct {
	ok bool
	// id is the id of the completion, the one of the audit entry.
	id string
	// at is when the call started.
	at time.Time
}

// ReadChecks returns the read-only checks of the acceptance run, in order.
// They modify nothing on the platform: the only call that leaves a trace is
// the chat completion of api-chat, which the audit check then finds in the
// journal. No result ever holds env.AdminKey.
func ReadChecks(env Env) []Check {
	if env.Model == "" {
		env.Model = DefaultModel
	}
	if env.AuditWait <= 0 {
		env.AuditWait = DefaultAuditWait
	}
	if env.HTTP == nil {
		env.HTTP, _ = HTTPClient("") // no file to read: never fails
	}
	r := &run{env: env}
	checks := []Check{
		{Name: "state", Run: r.state},
		{Name: "kubernetes", Run: r.kubernetes},
		{Name: "flux", Run: r.flux},
		{Name: "certificates", Run: r.certificates},
		{Name: "operator", Run: r.operator},
		{Name: "models", Run: r.models},
		{Name: "load-balancer", Run: r.loadBalancer},
		{Name: "tls", Run: r.tls},
		{Name: "api-chat", Run: r.apiChat},
		{Name: "auth", Run: r.auth},
		{Name: "grafana", Run: r.grafana},
		{Name: "sso", Run: r.sso},
		{Name: "chat-ui", Run: r.chatUI},
		{Name: "console", Run: r.console},
		{Name: "audit", Run: r.audit},
	}
	for i := range checks {
		check := checks[i].Run
		checks[i].Run = func(ctx context.Context) Result {
			res := check(ctx)
			res.Detail = Redact(res.Detail, env.AdminKey)
			res.Fix = Redact(res.Fix, env.AdminKey)
			return res
		}
	}
	return checks
}

func passed(format string, a ...any) Result {
	return Result{Level: LevelOK, Detail: fmt.Sprintf(format, a...)}
}

func warned(detail, fix string) Result { return Result{Level: LevelWarn, Detail: detail, Fix: fix} }

func failed(detail, fix string) Result { return Result{Level: LevelFail, Detail: detail, Fix: fix} }

func skipped(detail string) Result { return Result{Level: LevelSkip, Detail: detail} }
