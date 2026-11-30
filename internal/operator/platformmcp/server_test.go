// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package platformmcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/platformmcp"
)

const token = "jzmcp-test-token"

func cond(typ string, status metav1.ConditionStatus, reason string) metav1.Condition {
	return metav1.Condition{Type: typ, Status: status, Reason: reason, LastTransitionTime: metav1.Now()}
}

// server serves a platformmcp.Server over a fake cluster: tenants acme
// (ready, 1200 of 10000 tokens this month, quota exceeded false) and beta
// (not ready, usage of an older month), a shared and a dedicated model.
func server(t *testing.T, liteLLM error) *httptest.Server {
	t.Helper()
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	objs := []runtime.Object{
		&v1alpha1.Tenant{
			ObjectMeta: metav1.ObjectMeta{Name: "acme"},
			Spec: v1alpha1.TenantSpec{DisplayName: "Acme", TokenQuotaPerMonth: 10000, AllowedModels: []string{"qwen"},
				OIDCGroups: []string{"acme"}, Chat: &v1alpha1.TenantChat{Enabled: true}},
			Status: v1alpha1.TenantStatus{Namespace: "tenant-acme", Usage: v1alpha1.TenantUsage{Month: "2026-11", Tokens: 1200},
				Conditions: []metav1.Condition{cond(v1alpha1.ConditionReady, metav1.ConditionTrue, v1alpha1.ReasonReconciled)}},
		},
		&v1alpha1.Tenant{
			ObjectMeta: metav1.ObjectMeta{Name: "beta"},
			Status: v1alpha1.TenantStatus{Usage: v1alpha1.TenantUsage{Month: "2026-10", Tokens: 99},
				Conditions: []metav1.Condition{cond(v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonKeycloakUnavailable)}},
		},
		&v1alpha1.ModelDeployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "jazo-models", Name: "qwen"},
			Spec:       v1alpha1.ModelDeploymentSpec{Model: "qwen", Aliases: []string{"chat-default"}},
			Status: v1alpha1.ModelDeploymentStatus{Phase: "Ready", ReadyReplicas: 1,
				Conditions: []metav1.Condition{cond(v1alpha1.ConditionReady, metav1.ConditionTrue, v1alpha1.ReasonReconciled)}},
		},
		&v1alpha1.ModelDeployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "llama"},
			Spec:       v1alpha1.ModelDeploymentSpec{Model: "llama"},
			Status:     v1alpha1.ModelDeploymentStatus{Phase: "Downloading"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(objs...).Build()
	srv := &platformmcp.Server{
		Reader:        c,
		Token:         token,
		LiteLLMHealth: func(context.Context) error { return liteLLM },
		Clock:         func() time.Time { return time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC) },
		Version:       "test",
		Log:           logr.Discard(),
	}
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return hs
}

// bearer adds an Authorization header to every request.
type bearer struct {
	value string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.value != "" {
		r.Header.Set("Authorization", "Bearer "+b.value)
	}
	return b.next.RoundTrip(r)
}

func connect(t *testing.T, url, tok string) (*mcp.ClientSession, error) {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	tr := &mcp.StreamableClientTransport{
		Endpoint:             url + platformmcp.Path,
		HTTPClient:           &http.Client{Transport: bearer{tok, http.DefaultTransport}},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cs, err := c.Connect(ctx, tr, nil)
	if err == nil {
		t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err
}

func call[T any](t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (T, *mcp.CallToolResult) {
	t.Helper()
	var out T
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if res.IsError {
		return out, res
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s structured content %s: %v", name, b, err)
	}
	return out, res
}

func TestListToolsAllReadOnly(t *testing.T) {
	cs, err := connect(t, server(t, nil).URL, token)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %s is not annotated read-only", tool.Name)
		}
		if tool.Description == "" {
			t.Errorf("tool %s has no description", tool.Name)
		}
	}
	slices.Sort(names)
	want := []string{platformmcp.ToolUsage, platformmcp.ToolHealth, platformmcp.ToolModels, platformmcp.ToolTenants}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}
	if got := cs.InitializeResult().ServerInfo.Name; got != platformmcp.Name {
		t.Errorf("server name %q", got)
	}
}

func TestCallTools(t *testing.T) {
	cs, err := connect(t, server(t, nil).URL, token)
	if err != nil {
		t.Fatal(err)
	}

	tenants, _ := call[platformmcp.Tenants](t, cs, platformmcp.ToolTenants, nil)
	if len(tenants.Tenants) != 2 {
		t.Fatalf("tenants %+v", tenants)
	}
	a, b := tenants.Tenants[0], tenants.Tenants[1]
	if a.Name != "acme" || !a.Ready || !a.Chat || a.TokenQuotaPerMonth != 10000 || !slices.Equal(a.AllowedModels, []string{"qwen"}) {
		t.Errorf("acme %+v", a)
	}
	if b.Name != "beta" || b.Ready || b.Reason != v1alpha1.ReasonKeycloakUnavailable {
		t.Errorf("beta %+v", b)
	}

	models, _ := call[platformmcp.Models](t, cs, platformmcp.ToolModels, nil)
	if len(models.Models) != 2 || models.Models[0].ServedName != "qwen" || !models.Models[0].Ready ||
		models.Models[1].ServedName != "acme/llama" || models.Models[1].Ready {
		t.Errorf("models %+v", models)
	}

	usage, _ := call[platformmcp.Usage](t, cs, platformmcp.ToolUsage, nil)
	if usage.Month != "2026-11" || len(usage.Tenants) != 2 {
		t.Fatalf("usage %+v", usage)
	}
	if u := usage.Tenants[0]; u.Tokens != 1200 || u.Quota != 10000 || u.Percent != 12 {
		t.Errorf("acme usage %+v", u)
	}
	if u := usage.Tenants[1]; u.Tokens != 0 {
		t.Errorf("beta usage %+v: an older month counts as 0", u)
	}
	one, _ := call[platformmcp.Usage](t, cs, platformmcp.ToolUsage, map[string]any{"tenant": "beta"})
	if len(one.Tenants) != 1 || one.Tenants[0].Tenant != "beta" {
		t.Errorf("usage of beta %+v", one)
	}
	if _, res := call[platformmcp.Usage](t, cs, platformmcp.ToolUsage, map[string]any{"tenant": "nope"}); !res.IsError {
		t.Error("an unknown tenant must be a tool error")
	}

	health, _ := call[platformmcp.Health](t, cs, platformmcp.ToolHealth, nil)
	if health.LiteLLM != "ok" || health.TenantsReady != 1 || health.TenantsTotal != 2 || health.ModelsReady != 1 || health.ModelsTotal != 2 {
		t.Errorf("health %+v", health)
	}
	if len(health.Problems) != 2 {
		t.Errorf("problems %v, want beta and tenant-acme/llama", health.Problems)
	}
}

func TestHealthReportsLiteLLMDown(t *testing.T) {
	cs, err := connect(t, server(t, errors.New("down")).URL, token)
	if err != nil {
		t.Fatal(err)
	}
	health, _ := call[platformmcp.Health](t, cs, platformmcp.ToolHealth, nil)
	if health.LiteLLM != "indisponible" || !slices.Contains(health.Problems, "passerelle LiteLLM injoignable") {
		t.Errorf("health %+v", health)
	}
}

func TestAuthRejected(t *testing.T) {
	hs := server(t, nil)
	for name, tok := range map[string]string{"no token": "", "wrong token": "jzmcp-wrong", "prefix of the token": token[:5]} {
		t.Run(name, func(t *testing.T) {
			if _, err := connect(t, hs.URL, tok); err == nil {
				t.Fatal("connected without the right token")
			}
		})
	}
	// Raw request: 401 with a bearer challenge, no body detail.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+platformmcp.Path,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Basic "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("status %d, WWW-Authenticate %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	// The scheme is case-insensitive (RFC 7235); the token is not.
	for scheme, want := range map[string]int{"bearer": http.StatusOK, "BEARER": http.StatusOK, "Bearer": http.StatusOK} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+platformmcp.Path,
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`))
		req.Header.Set("Authorization", scheme+" "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("scheme %q: status %d, want %d", scheme, resp.StatusCode, want)
		}
	}
	req, _ = http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+platformmcp.Path, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "bearer "+strings.ToUpper(token))
	if resp, err := http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	} else if _ = resp.Body.Close(); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("token case changed: status %d, want 401", resp.StatusCode)
	}
	// Only Path is served.
	resp, err = http.Get(hs.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET / status %d, want 404", resp.StatusCode)
	}
}

func TestStartRefusesAnEmptyToken(t *testing.T) {
	s := &platformmcp.Server{Addr: "127.0.0.1:0", Log: logr.Discard()}
	if err := s.Start(t.Context()); err == nil {
		t.Fatal("started without a token")
	}
}

func TestStartServesUntilCancelled(t *testing.T) {
	s := &platformmcp.Server{Addr: "127.0.0.1:0", Token: token, Log: logr.Discard(),
		Reader: fake.NewClientBuilder().Build()}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Start(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return after cancel")
	}
}
