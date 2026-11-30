// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package platformmcp serves jazo-platform, the read-only MCP server of the
// operator (Streamable HTTP, official Go SDK): the tenants, the deployed
// models, the token consumption of the month and the health of the
// platform, for the Open WebUI admins (ADR 0008). Every tool only reads the
// manager's cache and the LiteLLM liveness endpoint: nothing is written.
// Requests need the bearer token of the Secret jazo-product/jazo-platform-mcp.
package platformmcp

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
)

const (
	// Name is the MCP implementation name, also the tool server name in Open WebUI.
	Name = "jazo-platform"
	// Path is the Streamable HTTP endpoint.
	Path = "/mcp"
	// DefaultAddr is the bind address of the dedicated port.
	DefaultAddr = ":8090"
)

// Server is the jazo-platform MCP server. It implements manager.Runnable.
type Server struct {
	// Reader reads the Tenants and ModelDeployments (the manager's cache).
	Reader client.Reader
	// Token is the bearer token every request must carry; never logged.
	Token string
	// Addr is the bind address; empty means DefaultAddr.
	Addr string
	// LiteLLMHealth checks the gateway; nil reports it unknown.
	LiteLLMHealth func(context.Context) error
	// Clock returns the current time; nil means time.Now.
	Clock func() time.Time
	// Version is reported to the clients.
	Version string
	// Log receives the server events (never a token).
	Log logr.Logger
}

// NeedLeaderElection implements manager.LeaderElectionRunnable: the
// operator runs a single replica without leader election.
func (s *Server) NeedLeaderElection() bool { return false }

// Start implements manager.Runnable: it serves until ctx is done.
func (s *Server) Start(ctx context.Context) error {
	if s.Token == "" {
		return errors.New("platformmcp: empty token")
	}
	addr := s.Addr
	if addr == "" {
		addr = DefaultAddr
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("platformmcp: listen %s: %w", addr, err)
	}
	// Stateless JSON responses: one bounded request per call, no
	// long-lived stream. No WriteTimeout, which would cut a slow tool call
	// (or an SSE response if JSONResponse were ever turned off).
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(l) }()
	s.Log.Info("MCP server jazo-platform listening", "addr", l.Addr().String(), "path", Path)
	select {
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shut)
	case err := <-errc:
		return err
	}
}

// Handler returns the HTTP handler: Path behind the bearer token check.
func (s *Server) Handler() http.Handler {
	m := s.mcpServer()
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return m },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux := http.NewServeMux()
	mux.Handle(Path, requireToken(s.Token, h, s.Log))
	return mux
}

// requireToken rejects a request without "Authorization: Bearer <token>"
// (scheme case-insensitive, RFC 7235). The digests make the comparison
// constant-time whatever the lengths.
func requireToken(token string, next http.Handler, log logr.Logger) http.Handler {
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, got, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		ok = ok && strings.EqualFold(scheme, "Bearer")
		sum := sha256.Sum256([]byte(got))
		if !ok || token == "" || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			log.V(1).Info("MCP request rejected: missing or wrong bearer token", "remote", r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", `Bearer realm="jazo-platform"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// readOnly are the annotations of every tool.
func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: ptr.To(false)}
}

// Tool names.
const (
	ToolTenants = "list_tenants"
	ToolModels  = "list_models"
	ToolUsage   = "get_monthly_usage"
	ToolHealth  = "get_platform_health"
)

func (s *Server) mcpServer() *mcp.Server {
	m := mcp.NewServer(&mcp.Implementation{Name: Name, Title: "Plateforme JAZO", Version: s.Version}, &mcp.ServerOptions{
		Instructions: "Outils en lecture seule sur l'état de la plateforme JAZO. Ils ne modifient rien.",
	})
	mcp.AddTool(m, &mcp.Tool{
		Name:        ToolTenants,
		Description: "Liste les locataires de la plateforme : nom, libellé, état, modèles autorisés, groupes Keycloak, quota mensuel de jetons.",
		Annotations: readOnly("Locataires"),
	}, s.tenants)
	mcp.AddTool(m, &mcp.Tool{
		Name:        ToolModels,
		Description: "Liste les modèles déployés : nom servi par la passerelle, alias, espace de noms, phase et répliques prêtes.",
		Annotations: readOnly("Modèles déployés"),
	}, s.models)
	mcp.AddTool(m, &mcp.Tool{
		Name:        ToolUsage,
		Description: "Donne la consommation de jetons du mois en cours par locataire, rapportée à son quota. Paramètre facultatif : tenant.",
		Annotations: readOnly("Consommation du mois"),
	}, s.usage)
	mcp.AddTool(m, &mcp.Tool{
		Name:        ToolHealth,
		Description: "Résume la santé de la plateforme : passerelle LiteLLM, locataires et modèles prêts, problèmes en cours.",
		Annotations: readOnly("Santé de la plateforme"),
	}, s.health)
	return m
}

// None is the input of the tools without parameters.
type None struct{}

// Tenant is one entry of list_tenants.
type Tenant struct {
	Name               string   `json:"name"`
	DisplayName        string   `json:"displayName,omitempty"`
	Ready              bool     `json:"ready"`
	Reason             string   `json:"reason,omitempty"`
	Namespace          string   `json:"namespace,omitempty"`
	AllowedModels      []string `json:"allowedModels"`
	OIDCGroups         []string `json:"oidcGroups"`
	TokenQuotaPerMonth int64    `json:"tokenQuotaPerMonth"`
	Chat               bool     `json:"chat"`
}

// Tenants is the output of list_tenants.
type Tenants struct {
	Tenants []Tenant `json:"tenants"`
}

// Model is one entry of list_models.
type Model struct {
	Namespace     string   `json:"namespace"`
	Name          string   `json:"name"`
	Model         string   `json:"model"`
	ServedName    string   `json:"servedName"`
	Aliases       []string `json:"aliases"`
	Phase         string   `json:"phase,omitempty"`
	ReadyReplicas int32    `json:"readyReplicas"`
	Ready         bool     `json:"ready"`
}

// Models is the output of list_models.
type Models struct {
	Models []Model `json:"models"`
}

// UsageInput is the input of get_monthly_usage.
type UsageInput struct {
	Tenant string `json:"tenant,omitempty" jsonschema:"nom d'un locataire ; vide : tous"`
}

// TenantUsage is one entry of get_monthly_usage.
type TenantUsage struct {
	Tenant string `json:"tenant"`
	Tokens int64  `json:"tokens"`
	// Quota is the monthly token quota, 0 meaning none.
	Quota         int64   `json:"quota"`
	Percent       float64 `json:"percent,omitempty"`
	QuotaExceeded bool    `json:"quotaExceeded"`
}

// Usage is the output of get_monthly_usage.
type Usage struct {
	// Month is the current month, YYYY-MM.
	Month   string        `json:"month"`
	Tenants []TenantUsage `json:"tenants"`
}

// Health is the output of get_platform_health.
type Health struct {
	// LiteLLM is "ok", "indisponible" or "inconnu".
	LiteLLM      string   `json:"litellm"`
	TenantsReady int      `json:"tenantsReady"`
	TenantsTotal int      `json:"tenantsTotal"`
	ModelsReady  int      `json:"modelsReady"`
	ModelsTotal  int      `json:"modelsTotal"`
	Problems     []string `json:"problems"`
}

func (s *Server) listTenants(ctx context.Context) ([]v1alpha1.Tenant, error) {
	var l v1alpha1.TenantList
	if err := s.Reader.List(ctx, &l); err != nil {
		return nil, fmt.Errorf("lecture des locataires : %w", err)
	}
	slices.SortFunc(l.Items, func(a, b v1alpha1.Tenant) int { return strings.Compare(a.Name, b.Name) })
	return l.Items, nil
}

func (s *Server) listModels(ctx context.Context) ([]v1alpha1.ModelDeployment, error) {
	var l v1alpha1.ModelDeploymentList
	if err := s.Reader.List(ctx, &l); err != nil {
		return nil, fmt.Errorf("lecture des modèles : %w", err)
	}
	slices.SortFunc(l.Items, func(a, b v1alpha1.ModelDeployment) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	return l.Items, nil
}

func ready(conds []metav1.Condition) (bool, string) {
	c := meta.FindStatusCondition(conds, v1alpha1.ConditionReady)
	if c == nil {
		return false, "condition Ready absente"
	}
	if c.Status == metav1.ConditionTrue {
		return true, ""
	}
	return false, c.Reason
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s *Server) tenants(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, Tenants, error) {
	items, err := s.listTenants(ctx)
	if err != nil {
		return nil, Tenants{}, err
	}
	out := Tenants{Tenants: []Tenant{}}
	for i := range items {
		t := &items[i]
		ok, reason := ready(t.Status.Conditions)
		out.Tenants = append(out.Tenants, Tenant{
			Name: t.Name, DisplayName: t.Spec.DisplayName, Ready: ok, Reason: reason,
			Namespace: t.Status.Namespace, AllowedModels: orEmpty(t.Spec.AllowedModels),
			OIDCGroups: orEmpty(t.Spec.OIDCGroups), TokenQuotaPerMonth: t.Spec.TokenQuotaPerMonth,
			Chat: t.Spec.Chat != nil && t.Spec.Chat.Enabled,
		})
	}
	return nil, out, nil
}

func (s *Server) models(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, Models, error) {
	items, err := s.listModels(ctx)
	if err != nil {
		return nil, Models{}, err
	}
	out := Models{Models: []Model{}}
	for i := range items {
		md := &items[i]
		ok, _ := ready(md.Status.Conditions)
		out.Models = append(out.Models, Model{
			Namespace: md.Namespace, Name: md.Name, Model: md.Spec.Model, ServedName: product.ServedName(md),
			Aliases: orEmpty(md.Spec.Aliases), Phase: md.Status.Phase, ReadyReplicas: md.Status.ReadyReplicas, Ready: ok,
		})
	}
	return nil, out, nil
}

func (s *Server) now() time.Time {
	if s.Clock != nil {
		return s.Clock()
	}
	return time.Now()
}

func (s *Server) usage(ctx context.Context, _ *mcp.CallToolRequest, in UsageInput) (*mcp.CallToolResult, Usage, error) {
	items, err := s.listTenants(ctx)
	if err != nil {
		return nil, Usage{}, err
	}
	month := s.now().UTC().Format("2006-01")
	out := Usage{Month: month, Tenants: []TenantUsage{}}
	for i := range items {
		t := &items[i]
		if in.Tenant != "" && t.Name != in.Tenant {
			continue
		}
		u := TenantUsage{Tenant: t.Name, Quota: t.Spec.TokenQuotaPerMonth,
			QuotaExceeded: meta.IsStatusConditionTrue(t.Status.Conditions, v1alpha1.ConditionQuotaExceeded)}
		// A usage of another month is stale: nothing consumed this month yet.
		if t.Status.Usage.Month == month {
			u.Tokens = t.Status.Usage.Tokens
		}
		if u.Quota > 0 {
			u.Percent = float64(u.Tokens*1000/u.Quota) / 10
		}
		out.Tenants = append(out.Tenants, u)
	}
	if in.Tenant != "" && len(out.Tenants) == 0 {
		return nil, Usage{}, fmt.Errorf("locataire inconnu : %s", in.Tenant)
	}
	return nil, out, nil
}

func (s *Server) health(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, Health, error) {
	out := Health{LiteLLM: "inconnu", Problems: []string{}}
	if s.LiteLLMHealth != nil {
		hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.LiteLLMHealth(hctx)
		cancel()
		out.LiteLLM = "ok"
		if err != nil {
			out.LiteLLM = "indisponible"
			out.Problems = append(out.Problems, "passerelle LiteLLM injoignable")
		}
	}
	tenants, err := s.listTenants(ctx)
	if err != nil {
		return nil, Health{}, err
	}
	for i := range tenants {
		out.TenantsTotal++
		if ok, reason := ready(tenants[i].Status.Conditions); ok {
			out.TenantsReady++
		} else {
			out.Problems = append(out.Problems, "locataire "+tenants[i].Name+" non prêt : "+reason)
		}
	}
	models, err := s.listModels(ctx)
	if err != nil {
		return nil, Health{}, err
	}
	for i := range models {
		md := &models[i]
		out.ModelsTotal++
		if ok, reason := ready(md.Status.Conditions); ok {
			out.ModelsReady++
		} else {
			out.Problems = append(out.Problems, "modèle "+md.Namespace+"/"+md.Name+" non prêt : "+reason)
		}
	}
	return nil, out, nil
}
