// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/api/apitest"
	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/promql"
)

// personas are the users of the fake issuer, offered on its sign-in page, with
// the full group paths Keycloak puts in the token (auth.RolesFromGroups):
// platform administrator, administrator and viewer of equipe-a, and a user
// without any role.
var personas = []struct {
	id     string
	groups []string
}{
	{"admin", []string{"/platform-admins"}},
	{"chef-a", []string{"/tenants/equipe-a/equipe-a.admins"}},
	{"lecteur-a", []string{"/tenants/equipe-a/equipe-a.viewers"}},
	{"sans-role", nil},
}

// backends are the fakes behind one handler; reset builds new ones.
type backends struct {
	product *devProduct
	audit   *devAudit
	metrics *devMetrics
}

func newBackends(now time.Time) *backends {
	return &backends{
		product: seedProduct(now),
		audit:   &devAudit{fake: &apitest.FakeAudit{Entries: auditEntries(now), Erased: erasures(now)}, base: now},
		metrics: &devMetrics{fake: &apitest.FakeMetrics{Answer: metricsAnswer}},
	}
}

// fail makes backend ("loki" or "prometheus") answer 503 backend_unavailable.
func (b *backends) fail(backend string) error {
	switch backend {
	case "loki":
		b.audit.down.Store(true)
	case "prometheus":
		b.metrics.down.Store(true)
	default:
		return fmt.Errorf("dépendance %q inconnue : loki ou prometheus attendu", backend)
	}
	return nil
}

func ready() []metav1.Condition {
	return []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Reconciled",
		LastTransitionTime: metav1.NewTime(time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC))}}
}

func tenant(name, display, gpu string, quota, used int64, month string, models ...string) *v1alpha1.Tenant {
	t := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: v1alpha1.TenantSpec{DisplayName: display, TokenQuotaPerMonth: quota, AllowedModels: models},
		Status: v1alpha1.TenantStatus{Conditions: ready(), Namespace: product.TenantNamespace(name),
			Usage: v1alpha1.TenantUsage{Month: month, Tokens: used}}}
	if gpu != "" {
		t.Spec.GPUQuota = resource.MustParse(gpu)
	}
	return t
}

func model(ns, name, catalogName, phase string, ready int32, gpu v1alpha1.GPUSpec, aliases ...string) *v1alpha1.ModelDeployment {
	return &v1alpha1.ModelDeployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: v1alpha1.ModelDeploymentSpec{Model: catalogName, Aliases: aliases, GPU: gpu,
			Autoscaling: v1alpha1.Autoscaling{MinReplicas: 1, MaxReplicas: 1, QueueTarget: 4}},
		Status: v1alpha1.ModelDeploymentStatus{Phase: phase, ReadyReplicas: ready}}
}

func key(tenant, name string, readyKey bool) *v1alpha1.ApiKey {
	k := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: product.TenantNamespace(tenant), Name: name,
		CreationTimestamp: metav1.NewTime(time.Date(2026, 11, 2, 10, 30, 0, 0, time.UTC))},
		Spec: v1alpha1.ApiKeySpec{Name: name}}
	if readyKey {
		k.Status.Conditions = ready()
	}
	return k
}

// hostileTenant is a tenant whose display name is hostile (Review Focus 4):
// markup and script calling alert(), a bidirectional override, then 10 000
// characters. Seeded directly: the API refuses such a name.
const hostileTenant = "hostile"

var hostileDisplayName = `<script>alert("xss")</script><img src=x onerror="alert('xss')">` + "\u202egnp.exe\u202c " + strings.Repeat("A", 10_000)

// seedProduct is the cluster as `jazo install` leaves it, plus two teams and
// a hostile one: the tenants default, chat, equipe-a, equipe-b and
// hostileTenant; two shared models, one
// applied by the platform's Flux; one dedicated instance of equipe-a; keys,
// among them the installer's default-admin and the key of the chat interface
// (controlled by another object). The operator's part is played by
// devProduct.
func seedProduct(now time.Time) *devProduct {
	month := now.UTC().Format("2006-01")
	small := model(product.SharedNamespace, "qwen2-5-0-5b", "qwen2.5-0.5b-instruct", "Running", 1, v1alpha1.GPUSpec{}, "chat-default")
	small.Labels = map[string]string{product.FluxKustomizationLabel: "models"}
	chatKey := key(product.ChatTenant, "chat", true)
	chatKey.OwnerReferences = []metav1.OwnerReference{{APIVersion: "jazo.ai/v1alpha1", Kind: "Tenant", Name: product.ChatTenant,
		UID: "uid-tenant-chat", Controller: new(true)}}
	f := apitest.NewFake().
		AddTenant(tenant(product.DefaultTenant, "Locataire par défaut", "", 0, 182_340, month, "chat-default", "qwen2.5-0.5b-instruct")).
		AddTenant(tenant(product.ChatTenant, "Interface de chat", "", 0, 51_200, month, "chat-default")).
		AddTenant(tenant("equipe-a", "Équipe A", "1", 2_000_000, 734_902, month, "chat-default", "equipe-a/qwen2.5-0.5b-instruct")).
		AddTenant(tenant("equipe-b", "Équipe B", "2", 500_000, 0, month, "chat-default", "mistral-7b-instruct-v0.3-awq")).
		AddTenant(tenant(hostileTenant, hostileDisplayName, "", 0, 0, month, "chat-default")).
		AddModel(small).
		AddModel(model(product.SharedNamespace, "mistral-7b", "mistral-7b-instruct-v0.3-awq", "Pending", 0, v1alpha1.GPUSpec{Count: 1})).
		AddModel(model(product.TenantNamespace("equipe-a"), "qwen-a", "qwen2.5-0.5b-instruct", "Running", 1, v1alpha1.GPUSpec{})).
		AddKey(key(product.DefaultTenant, product.AdminKeyName, true)).
		AddKey(chatKey).
		AddKey(key("equipe-a", "app-web", true)).
		AddKey(key("equipe-a", "batch-nuit", false)).
		AddKey(key("equipe-b", "integration", true))
	p := &devProduct{FakeProduct: f, modelStart: modelStartDelay, slowKey: slowKeyDelay, applied: map[string]int{}}
	f.OnCreateKey = p.issueKey
	return p
}

// The behaviours of the operator the browser tests choose by name or wait
// for (Review Focus 3 and 5 of J3c).
const (
	// keyNotIssuedPrefix: a key whose name starts with it gets no Secret, as
	// when the operator refuses it or is too slow: the API answers 504
	// key_not_issued, and the key stays listed, NotReady.
	keyNotIssuedPrefix = "sans-valeur"
	// slowKeyPrefix: a key whose name starts with it is issued after
	// slowKeyDelay, so that its creation stays in flight a while.
	slowKeyPrefix = "lente"
	slowKeyDelay  = 3 * time.Second
	// modelStartDelay: a model applied through the API is Pending, then
	// Running with its minimum of ready replicas this long after.
	modelStartDelay = 2 * time.Second
)

// devProduct plays the operator on top of the fake: a tenant created through
// the API becomes ready; a model applied through it is pending, then runs
// after modelStart; a key gets its Secret (see issueKey).
type devProduct struct {
	*apitest.FakeProduct
	modelStart, slowKey time.Duration

	mu sync.Mutex
	// applied counts the applications and deletions of each model through
	// the API: a start scheduled for an earlier one is dropped.
	applied map[string]int
}

// issueKey is the operator's part for a new key: its Secret, then its Ready
// condition; none for keyNotIssuedPrefix (Ready false), late for
// slowKeyPrefix.
func (p *devProduct) issueKey(f *apitest.FakeProduct, k *v1alpha1.ApiKey) {
	switch {
	case strings.HasPrefix(k.Name, keyNotIssuedPrefix):
		k.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: "NotIssued",
			Message: "jazo-api-dev : clé jamais émise", LastTransitionTime: metav1.NewTime(time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC))}}
		f.AddKey(k)
		return
	case strings.HasPrefix(k.Name, slowKeyPrefix):
		time.Sleep(p.slowKey)
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	f.AddSecret(k.Namespace, product.KeySecretName(k.Name), "sk-dev-"+hex.EncodeToString(b), k.UID)
	k.Status.Conditions = ready()
	f.AddKey(k)
}

func (p *devProduct) CreateTenant(ctx context.Context, t *v1alpha1.Tenant) error {
	if err := p.FakeProduct.CreateTenant(ctx, t); err != nil {
		return err
	}
	if stored, ok := p.Tenant(t.Name); ok {
		stored.Status.Conditions = ready()
		stored.Status.Namespace = product.TenantNamespace(t.Name)
		p.AddTenant(stored)
	}
	return nil
}

func (p *devProduct) ApplyModelDeployment(ctx context.Context, md *v1alpha1.ModelDeployment) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.FakeProduct.ApplyModelDeployment(ctx, md); err != nil {
		return err
	}
	if stored, ok := p.Model(md.Namespace, md.Name); ok && stored.Status.Phase == "" {
		stored.Status.Phase = "Pending"
		p.AddModel(stored)
		id := md.Namespace + "/" + md.Name
		p.applied[id]++
		gen, ns, name := p.applied[id], md.Namespace, md.Name
		time.AfterFunc(p.modelStart, func() { p.start(ns, name, gen) })
	}
	return nil
}

// start makes a pending model run, unless it was applied again or deleted
// since (gen).
func (p *devProduct) start(ns, name string, gen int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.applied[ns+"/"+name] != gen {
		return
	}
	if m, ok := p.Model(ns, name); ok && m.Status.Phase == "Pending" {
		m.Status.Phase = "Running"
		m.Status.ReadyReplicas = m.Spec.Autoscaling.MinReplicas
		p.AddModel(m)
	}
}

func (p *devProduct) DeleteModelDeployment(ctx context.Context, ns, name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.applied[ns+"/"+name]++
	return p.FakeProduct.DeleteModelDeployment(ctx, ns, name)
}

// hostile are values for the tests of hostile content (Review Focus 4): markup
// and script, a very long value, control and bidirectional characters.
var hostile = []string{
	`<script>window.__xss=1</script>`,
	`<img src=x onerror="window.__xss=1">`,
	`"'><svg onload=window.__xss=1>`,
	strings.Repeat("A", 10_000),
	"ligne\nretour\r\ttab\x00nul\x07cloche\x1b[31mrouge",
	"\u202egnp.exe\u202c \u2066isolé\u2069 \u200bsans-largeur",
	`javascript:window.__xss=1`,
	`{{constructor.constructor('window.__xss=1')()}}`,
}

// auditEntries are 100 entries over the last 50 minutes, newest first, in the
// four tenants; one in ten carries hostile values in every free-text field
// (end_user included).
func auditEntries(now time.Time) []audit.Entry {
	type caller struct{ tenant, key, model, served, backend string }
	callers := []caller{
		{"equipe-a", "app-web", "chat-default", "qwen2.5-0.5b-instruct", "jazo-models-qwen2-5-0-5b"},
		{"equipe-a", "app-web", "equipe-a/qwen2.5-0.5b-instruct", "qwen2.5-0.5b-instruct", "tenant-equipe-a-qwen-a"},
		{"equipe-b", "integration", "mistral-7b-instruct-v0.3-awq", "mistral-7b-instruct-v0.3-awq", "jazo-models-mistral-7b"},
		{"default", "default-admin", "chat-default", "qwen2.5-0.5b-instruct", "jazo-models-qwen2-5-0-5b"},
		{"chat", "chat", "chat-default", "qwen2.5-0.5b-instruct", "jazo-models-qwen2-5-0-5b"},
	}
	users := []string{"alice@equipe-a.example", "bob@equipe-a.example", "", "chloe@equipe-b.example", "admin@jazo.local"}
	out := make([]audit.Entry, 0, 100)
	for n := range 100 {
		c := callers[n%len(callers)]
		e := audit.Entry{
			Time: now.Add(-time.Duration(n) * 30 * time.Second).UTC(), ID: fmt.Sprintf("chatcmpl-dev-%03d", n),
			Tenant: c.tenant, Key: c.key, Model: c.model, ServedModel: c.served, Backend: c.backend,
			CallType: "acompletion", PromptTokens: int64(40 + n*7%300), CompletionTokens: int64(20 + n*13%500),
			LatencyMS: int64(120 + n*37%2000), Status: audit.StatusSuccess, EndUser: users[n%len(users)],
		}
		if n%7 == 3 {
			e.Status, e.ErrorCode, e.ErrorClass, e.CompletionTokens = audit.StatusFailure, "429", "RateLimitError", 0
		}
		if n%10 == 5 {
			h := func(k int) string { return hostile[(n/10+k)%len(hostile)] }
			// The id keeps its hostile text and stays unique, as Loki's are.
			e.ID = h(0) + fmt.Sprintf("-%03d", n)
			e.Key, e.Model, e.ServedModel, e.Backend, e.CallType = h(1), h(2), h(3), h(4), h(5)
			e.Status, e.ErrorCode, e.ErrorClass, e.EndUser = audit.StatusFailure, h(6), h(7), h(8)
		}
		out = append(out, e)
	}
	return out
}

// erasures are the erasure requests Loki knows, newest first: one per status,
// one of the calls without a team, and one not made by jazo audit erase
// (empty tenant).
func erasures(now time.Time) []audit.Erasure {
	at := func(d time.Duration) time.Time { return now.Add(-d).UTC().Truncate(time.Second) }
	origin := time.Unix(0, 0).UTC()
	return []audit.Erasure{
		{Tenant: "equipe-b", From: origin, To: at(10 * time.Minute), CreatedAt: at(10 * time.Minute), Status: "40% Complete"},
		{Tenant: audit.PlatformTenant, From: origin, To: at(2 * time.Hour), CreatedAt: at(2 * time.Hour), Status: "received"},
		{Tenant: "equipe-a", From: origin, To: at(26 * time.Hour), CreatedAt: at(26 * time.Hour), Status: "processed"},
		{Tenant: "", From: at(30 * 24 * time.Hour), To: at(29 * 24 * time.Hour), CreatedAt: at(28 * 24 * time.Hour), Status: "unknown"},
	}
}

// devAudit is the journal of the development server: the fake's entries keep
// their age (relative to base, the time of the last reset) so that they stay
// in the default last hour, filtered like Loki would, unless down.
type devAudit struct {
	fake *apitest.FakeAudit
	base time.Time
	down atomic.Bool
}

func (a *devAudit) Query(ctx context.Context, f audit.Filter) ([]audit.Entry, error) {
	if a.down.Load() {
		return nil, &audit.StatusError{Status: 503, What: "query", Body: "jazo-api-dev: Loki arrêté"}
	}
	entries, err := a.fake.Query(ctx, f)
	if err != nil {
		return nil, err
	}
	shift := time.Since(a.base)
	until, since := f.Until, f.Since
	if until.IsZero() {
		until = time.Now()
	}
	if since.IsZero() {
		since = until.Add(-time.Hour)
	}
	var out []audit.Entry
	for _, e := range entries {
		e.Time = e.Time.Add(shift)
		switch {
		case f.Tenant != "" && e.Tenant != f.Tenant, f.Status != "" && e.Status != f.Status,
			f.Model != "" && e.Model != f.Model, f.EndUser != "" && e.EndUser != f.EndUser,
			e.Time.Before(since), e.Time.After(until):
			continue
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(x, y audit.Entry) int { return y.Time.Compare(x.Time) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (a *devAudit) Erasures(ctx context.Context) ([]audit.Erasure, error) {
	if a.down.Load() {
		return nil, &audit.StatusError{Status: 503, What: "erasures", Body: "jazo-api-dev: Loki arrêté"}
	}
	return a.fake.Erasures(ctx)
}

// devMetrics is the Prometheus of the development server, unless down.
type devMetrics struct {
	fake *apitest.FakeMetrics
	down atomic.Bool
}

func (m *devMetrics) Vector(ctx context.Context, query string) ([]promql.Sample, error) {
	if m.down.Load() {
		return nil, &promql.StatusError{Status: 503, Body: "jazo-api-dev: Prometheus arrêté"}
	}
	return m.fake.Vector(ctx, query)
}

// series are the values of the recording rules by tenant (tokens rate: per
// second over one hour).
var series = map[string]map[string]float64{
	"jazo:cost_per_hour:tenant": {"equipe-a": 0.42, "equipe-b": 0.79, "default": 0.11, "chat": 0.05, "_platform": 0.02, "_non_attribue": 0.79},
	"jazo:gpu_allocated:tenant": {"equipe-a": 0.5, "equipe-b": 1, "default": 0.25, "chat": 0.25, "_non_attribue": 1},
	"jazo:tokens:tenant:rate1h": {"equipe-a": 12.5, "equipe-b": 3.2, "default": 4.1, "chat": 1.7},
	"jazo_tenant_tokens_used":   {"equipe-a": 734_902, "equipe-b": 0, "default": 182_340, "chat": 51_200},
}

var tenantMatcher = regexp.MustCompile(`\{tenant="([^"]*)"\}`)

// metricsAnswer answers the constant queries of internal/api/metrics.go.
func metricsAnswer(query string) []promql.Sample {
	if strings.Contains(query, "jazo_modeldeployment_phase") {
		return []promql.Sample{{Labels: map[string]string{"phase": "Running"}, Value: 2}, {Labels: map[string]string{"phase": "Pending"}, Value: 1}}
	}
	for name, byTenant := range series {
		if !strings.Contains(query, name+"{") && !strings.Contains(query, name+")") {
			continue
		}
		if m := tenantMatcher.FindStringSubmatch(query); m != nil {
			v, ok := byTenant[m[1]]
			if !ok {
				return []promql.Sample{}
			}
			return []promql.Sample{{Labels: map[string]string{"tenant": m[1]}, Value: v}}
		}
		total := 0.0
		for _, v := range byTenant {
			total += v
		}
		return []promql.Sample{{Labels: map[string]string{}, Value: total}}
	}
	return []promql.Sample{}
}
