// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/state"
)

const (
	testKey      = "sk-verify-secret-123"
	testDomain   = "example.com"
	testRevision = "v0.3.0"
	testChatID   = "chatcmpl-verify-1"
	testLBIP     = "203.0.113.10"
)

var (
	kustomizationGVR = schema.GroupVersionResource{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}
	helmReleaseGVR   = schema.GroupVersionResource{Group: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases"}
)

// platform is a fake installed platform: one TLS server answering for every
// host of the domain, a fake cluster, an audit journal and a local state.
type platform struct {
	t    *testing.T
	srv  *httptest.Server
	port string
	// caPEM is the authority of the certificate of srv; roots trusts it.
	caPEM []byte
	roots *x509.CertPool

	mu sync.Mutex
	// routes replaces the default answer of "<host> <path>" (host without
	// domain: "api /v1/chat/completions").
	routes map[string]http.HandlerFunc
	// refused are the hosts (without domain) whose connections are refused.
	refused map[string]bool
	// hits counts the requests per "<host> <path>".
	hits map[string]int

	dyn   *dynamicfake.FakeDynamicClient
	typed *kubefake.Clientset
	audit *fakeAudit
	st    *state.Cluster
}

type certOptions struct {
	issuer   string
	notAfter time.Time
}

// newPlatform starts a platform where every check passes, in the cloud profile.
func newPlatform(t *testing.T) *platform { return newPlatformCert(t, certOptions{}) }

func newPlatformCert(t *testing.T, opts certOptions) *platform {
	t.Helper()
	p := &platform{t: t, routes: map[string]http.HandlerFunc{}, refused: map[string]bool{}, hits: map[string]int{}}

	cert, ca := issue(t, opts)
	p.caPEM = ca
	p.roots = x509.NewCertPool()
	p.roots.AppendCertsFromPEM(ca)
	p.srv = httptest.NewUnstartedServer(http.HandlerFunc(p.serve))
	p.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // refused handshakes are part of the tests
	p.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	p.srv.StartTLS()
	t.Cleanup(p.srv.Close)
	_, p.port, _ = net.SplitHostPort(p.srv.Listener.Addr().String())

	p.dyn = dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		kustomizationGVR:   "KustomizationList",
		helmReleaseGVR:     "HelmReleaseList",
		certificateGVR:     "CertificateList",
		modelDeploymentGVR: "ModelDeploymentList",
	})
	p.add(kustomizationGVR, fluxObject("Kustomization", "flux-system", "platform-core", true, testRevision+"@sha256:abc"))
	p.add(kustomizationGVR, fluxObject("Kustomization", "flux-system", "product-api", true, testRevision+"@sha256:abc"))
	p.add(helmReleaseGVR, fluxObject("HelmRelease", "jazo-auth", "keycloak", true, ""))
	p.add(certificateGVR, certificate("jazo-gateway", "jazo-tls", true))
	p.add(modelDeploymentGVR, modelDeployment("tenant-default", "chat-default", "Running"))

	p.typed = kubefake.NewSimpleClientset(operator(1), envoyService(testLBIP))
	p.typed.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.35.1"}

	p.audit = &fakeAudit{entries: []audit.Entry{{ID: testChatID, Tenant: DefaultTenant, Model: DefaultModel, EndUser: "alice@client.example"}}}

	dir := t.TempDir()
	kubeconfig, adminKey := filepath.Join(dir, "kubeconfig"), filepath.Join(dir, "admin.key")
	write(t, kubeconfig, "apiVersion: v1\n", 0o600)
	write(t, adminKey, testKey+"\n", 0o600)
	https := 0
	if _, err := fmt.Sscanf(p.port, "%d", &https); err != nil {
		t.Fatal(err)
	}
	p.st = &state.Cluster{
		Name: "jazo", Profile: string(config.ProfileCloud), Domain: testDomain,
		Kubeconfig: kubeconfig, AdminKeyPath: adminKey, Tenant: DefaultTenant,
		PlatformCoreVersion: testRevision,
		Endpoints: map[string]string{
			"api": p.url("api"), "auth": p.url("auth"), "grafana": p.url("grafana"), "chat": p.url("chat"),
		},
		Config: &config.Config{Profile: config.ProfileCloud, Domain: testDomain, Ports: config.Ports{HTTP: 80, HTTPS: https}, LoadBalancerIP: testLBIP},
	}
	return p
}

// url is the public address of host: https://<host>.example.com:<port>.
func (p *platform) url(host string) string {
	return "https://" + host + "." + testDomain + ":" + p.port
}

// env is the Env of a run against the platform.
func (p *platform) env() Env {
	return Env{
		State: p.st, Kube: &kube.Client{Dynamic: p.dyn, Typed: p.typed}, HTTP: p.client(p.roots),
		AdminKey: testKey, Audit: p.audit, AuditWait: 2 * time.Second, Version: "v0.3.0", Facts: &Facts{},
	}
}

// client is an HTTP client like the one of jazo verify, trusting roots, whose
// connections all land on the server of the platform whatever the host name.
func (p *platform) client(roots *x509.CertPool) *http.Client {
	hc := newHTTPClient(roots)
	tr := hc.Transport.(*http.Transport)
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		p.mu.Lock()
		refused := p.refused[strings.TrimSuffix(host, "."+testDomain)]
		p.mu.Unlock()
		if refused {
			return nil, &net.OpError{Op: "dial", Net: network, Err: fmt.Errorf("connection refused")}
		}
		return (&net.Dialer{}).DialContext(ctx, network, p.srv.Listener.Addr().String())
	}
	p.t.Cleanup(tr.CloseIdleConnections)
	return hc
}

// route replaces the answer of "<host> <path>".
func (p *platform) route(key string, h http.HandlerFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.routes[key] = h
}

// status makes "<host> <path>" answer code with an empty body.
func (p *platform) status(key string, code int) {
	p.route(key, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
}

// refuse makes every connection to host fail.
func (p *platform) refuse(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refused[host] = true
}

func (p *platform) hit(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hits[key]
}

func (p *platform) serve(w http.ResponseWriter, r *http.Request) {
	name := r.Host // without port when the address omits the default one
	if host, _, err := net.SplitHostPort(r.Host); err == nil {
		name = host
	}
	key := strings.TrimSuffix(name, "."+testDomain) + " " + r.URL.Path
	p.mu.Lock()
	p.hits[key]++
	h := p.routes[key]
	p.mu.Unlock()
	if h != nil {
		h(w, r)
		return
	}
	issuer := p.url("auth") + realmPath
	switch key {
	case "api /health/liveliness":
		writeJSON(w, http.StatusOK, "I'm alive!")
	case "api /v1/chat/completions":
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"message": "clé refusée"}})
			return
		}
		writeJSON(w, http.StatusOK, chatAnswer(testChatID, "Bonjour !", ""))
	case "auth /realms/jazo/.well-known/openid-configuration":
		writeJSON(w, http.StatusOK, map[string]any{"issuer": issuer})
	case "auth /realms/jazo/protocol/openid-connect/auth":
		_, _ = w.Write([]byte("<html>Connexion</html>"))
	case "grafana /api/health":
		writeJSON(w, http.StatusOK, map[string]any{"database": "ok"})
	case "grafana /login/generic_oauth":
		http.Redirect(w, r, issuer+"/protocol/openid-connect/auth?client_id=grafana", http.StatusFound)
	case "chat /health":
		writeJSON(w, http.StatusOK, map[string]any{"status": true})
	case "console /console-config.json":
		writeJSON(w, http.StatusOK, map[string]any{"issuer": issuer, "clientId": "jazo-console", "grafanaUrl": p.url("grafana"), "version": "v0.3.0"})
	case "console /healthz":
		_, _ = w.Write([]byte("ok"))
	default:
		http.NotFound(w, r)
	}
}

func chatAnswer(id, content, reasoning string) map[string]any {
	msg := map[string]any{"role": "assistant", "content": content}
	if reasoning != "" {
		msg["reasoning_content"] = reasoning
	}
	return map[string]any{"id": id, "choices": []any{map[string]any{"message": msg}}}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// add creates o in the fake cluster.
func (p *platform) add(gvr schema.GroupVersionResource, o *unstructured.Unstructured) {
	p.t.Helper()
	if _, err := p.dyn.Resource(gvr).Namespace(o.GetNamespace()).Create(context.Background(), o, metav1.CreateOptions{}); err != nil {
		p.t.Fatal(err)
	}
}

// remove deletes namespace/name from the fake cluster.
func (p *platform) remove(gvr schema.GroupVersionResource, namespace, name string) {
	p.t.Helper()
	if err := p.dyn.Resource(gvr).Namespace(namespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		p.t.Fatal(err)
	}
}

// run plays the read checks and returns the results by name.
func (p *platform) run(env Env) map[string]Result {
	p.t.Helper()
	return byName(Run(context.Background(), ReadChecks(env), 10*time.Second, nil))
}

func byName(results []Result) map[string]Result {
	out := map[string]Result{}
	for _, r := range results {
		out[r.Name] = r
	}
	return out
}

// want checks the level of the result name, and that its detail and fix
// together hold every fragment.
func want(t *testing.T, got map[string]Result, name string, level Level, fragments ...string) {
	t.Helper()
	r, found := got[name]
	if !found {
		t.Errorf("%s: no result", name)
		return
	}
	if r.Level != level {
		t.Errorf("%s: level = %s, want %s (%s | %s)", name, r.Level, level, r.Detail, r.Fix)
	}
	if r.Level == LevelFail && r.Fix == "" {
		t.Errorf("%s: failed without a fix (%s)", name, r.Detail)
	}
	text := r.Detail + " | " + r.Fix
	for _, f := range fragments {
		if !strings.Contains(text, f) {
			t.Errorf("%s: %q does not hold %q", name, text, f)
		}
	}
}

// onlyFailure checks that name is the only failed check of got.
func onlyFailure(t *testing.T, got map[string]Result, name string) {
	t.Helper()
	for n, r := range got {
		if r.Level == LevelFail && n != name {
			t.Errorf("%s failed too: %s", n, r.Detail)
		}
	}
	if got[name].Level != LevelFail {
		t.Errorf("%s: level = %s, want fail (%s)", name, got[name].Level, got[name].Detail)
	}
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func fluxObject(kind, namespace, name string, ready bool, revision string) *unstructured.Unstructured {
	apiVersion := "kustomize.toolkit.fluxcd.io/v1"
	if kind == "HelmRelease" {
		apiVersion = "helm.toolkit.fluxcd.io/v2"
	}
	status, reason := "True", "ReconciliationSucceeded"
	if !ready {
		status, reason = "False", "HealthCheckFailed"
	}
	o := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiVersion, "kind": kind,
		"metadata": map[string]any{"namespace": namespace, "name": name},
		"status":   map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": status, "reason": reason}}},
	}}
	if revision != "" {
		_ = unstructured.SetNestedField(o.Object, revision, "status", "lastAppliedRevision")
	}
	return o
}

func certificate(namespace, name string, ready bool) *unstructured.Unstructured {
	status := "True"
	if !ready {
		status = "False"
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]any{"namespace": namespace, "name": name},
		"status":   map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": status}}},
	}}
}

func modelDeployment(namespace, name, phase string) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "jazo.ai/v1alpha1", "kind": "ModelDeployment",
		"metadata": map[string]any{"namespace": namespace, "name": name},
	}}
	if phase != "" {
		_ = unstructured.SetNestedField(o.Object, phase, "status", "phase")
	}
	return o
}

func operator(available int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: operatorNamespace, Name: operatorDeployment},
		Status:     appsv1.DeploymentStatus{Replicas: 1, AvailableReplicas: available},
	}
}

func envoyService(ip string) *corev1.Service {
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{
		Namespace: "envoy-gateway-system", Name: "envoy-jazo",
		Labels: map[string]string{
			"gateway.envoyproxy.io/owning-gateway-name":      "jazo",
			"gateway.envoyproxy.io/owning-gateway-namespace": "jazo-gateway",
		},
	}}
	if ip != "" {
		svc.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: ip}}
	}
	return svc
}

// fakeAudit is an audit journal. It answers entries from the call number
// after (0: at once), and err on every call when set.
type fakeAudit struct {
	mu      sync.Mutex
	entries []audit.Entry
	after   int
	err     error
	calls   int
	filters []audit.Filter
}

func (f *fakeAudit) Query(_ context.Context, filter audit.Filter) ([]audit.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.filters = append(f.filters, filter)
	if f.err != nil {
		return nil, f.err
	}
	if f.calls <= f.after {
		return nil, nil
	}
	return f.entries, nil
}

// issue makes a certificate for *.example.com signed by a new authority
// named opts.issuer, and that authority in PEM.
func issue(t *testing.T, opts certOptions) (tls.Certificate, []byte) {
	t.Helper()
	if opts.issuer == "" {
		opts.issuer = "JAZO test CA"
	}
	if opts.notAfter.IsZero() {
		opts.notAfter = time.Now().Add(90 * 24 * time.Hour)
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: opts.issuer},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "*." + testDomain},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: opts.notAfter,
		DNSNames: []string{testDomain, "*." + testDomain},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
}
