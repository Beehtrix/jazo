// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// Audit journal (J3a, components/audit): LiteLLM posts every call to the
// filtering collector, which writes the closed list of audit fields
// (internal/audit) to Loki. Loki and the collector are reached through
// kubectl port-forward: no HTTPRoute exposes them. The product reads and
// erases the journal with jazo audit (its own port-forward, client-go); this
// file checks it with its own Loki client, an independent witness.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/audit"
	chatop "jazo.ai/platform/internal/operator/chat"
	"jazo.ai/platform/internal/operator/common"
)

const (
	auditNS        = "jazo-monitoring"
	lokiService    = "jazo-audit-loki"
	collectorName  = "jazo-audit-collector"
	auditEndUser   = "e2e@jazo.local"
	auditCanary    = "CANARY-E2E-J3A"
	auditTokenName = "X-Jazo-Audit-Token"
	// An entry reaches Loki within one LiteLLM flush (5 s), the collector
	// and the Loki ingester: 90 s is the bound of the design.
	auditWait = 90 * time.Second
	// The search for the canary reads every stream of this window: longer
	// than the whole e2e run.
	auditWindow = 6 * time.Hour
	// lokiLimit is the line limit of one query: a query returning that many
	// lines may have missed some.
	lokiLimit = 5000
	// The context of llama-server is 4 096 tokens (internal/operator/
	// modeldeployment): this prompt exceeds it, so the engine refuses it.
	refusedWords = 6000
	// The querier of Loki reloads the delete requests every 5 minutes
	// (deleteRequestsClient, Loki 3.7.9): an erasure shows within that, and
	// the bound of the design is 15 minutes.
	eraseWait = 15 * time.Minute
	// A tenant that never had an entry, for the erasure without effect.
	tenantNoEntry = "e2e-sans-entree"
)

// auditLabels are the only index labels of the journal (D17).
var auditLabels = []string{"service_name", "status", "tenant"}

// (g) the audit journal after the install.
func auditJournal(t *testing.T, e *productEnv) {
	ctx := e.ctx
	key := e.chat.chatKey
	if key == "" {
		var err error
		if key, err = readSecret(ctx, e, chatNS, chatKeySecret, "api-key"); err != nil {
			t.Fatalf("exported key of the tenant chat: %v", err)
		}
	}
	alias, err := kubectl(ctx, e.kubeconfig, "-n", common.TenantNamespace(chatTeam), "get", "apikey", chatop.KeyName,
		"-o", "jsonpath={.status.keyAlias}")
	if err != nil || alias == "" {
		t.Fatalf("alias of the chat key: %v: %q", err, alias)
	}
	loki, stop, err := portForward(ctx, e.kubeconfig, auditNS, "svc/"+lokiService, 3100)
	if err != nil {
		t.Fatalf("port-forward to Loki: %v", err)
	}
	defer stop()
	lk := lokiClient{hc: &http.Client{Timeout: time.Minute}, base: loki}

	idA := auditSuccess(t, e, lk, key, alias)
	auditCanaryAbsent(t, e, lk, key)
	auditCollectorToken(t, e)
	auditFailures(t, e, lk, key)
	auditCollectorDown(t, e, key)
	auditErase(t, e, lk, idA)
	operatorMetrics(t, e)
	costRules(t, e)
	logAuditMeasures(t, e)
}

// Operator gauges read back from Prometheus (scraped through the
// ServiceMonitor jazo-operator): the local model of jazo-models.
const (
	sharedModelNS   = "jazo-models"
	sharedModelName = "qwen2-5-0-5b"
	// One scrape (30 s) after the reconcile that publishes a series, and one
	// quota evaluation (60 s) for the usage.
	metricsWait = 3 * time.Minute
)

// (g-metrics) the operator metrics in Prometheus: the local model, a shared
// llama.cpp instance with one ready replica, counts 0.5 GPU
// (--simulated-gpu-share of clusters/local), is Running and registers its two
// LiteLLM names; the tenant chat, which called it in (c2) and (a), has used
// tokens this month. Nothing here reads the audit journal.
func operatorMetrics(t *testing.T, e *productEnv) {
	t.Helper()
	sel := fmt.Sprintf(`{namespace=%q,name=%q}`, sharedModelNS, sharedModelName)
	checks := []struct {
		query string
		ok    func([]promSample) bool
	}{
		{"jazo_modeldeployment_gpu_allocated" + sel, func(s []promSample) bool {
			return len(s) == 1 && s[0].value == 0.5 && s[0].labels["shared"] == "true" && s[0].labels["tenant"] == ""
		}},
		{"jazo_modeldeployment_phase" + sel, func(s []promSample) bool {
			return len(s) == 1 && s[0].labels["phase"] == "Running" && s[0].value == 1
		}},
		{"jazo_modeldeployment_litellm_model" + sel, func(s []promSample) bool { return len(s) == 2 }},
		{fmt.Sprintf(`jazo_tenant_tokens_used{tenant=%q}`, chatTeam), func(s []promSample) bool {
			return len(s) == 1 && s[0].value > 0
		}},
	}
	for _, c := range checks {
		ok, last := poll(e.ctx, metricsWait, 10*time.Second, func() (bool, string) {
			s, err := promQuery(e.ctx, e.kc, c.query)
			if err != nil {
				return false, err.Error()
			}
			return c.ok(s), fmt.Sprint(s)
		})
		if !ok {
			t.Errorf("(g-metrics) %s: unexpected after %s: %s", c.query, metricsWait, last)
			continue
		}
		t.Logf("(g-metrics) %s = %s", c.query, last)
	}
}

// e2eGPUHour is cost.gpuHour of test/e2e/jazo.yaml.
const e2eGPUHour = 0.79

// (g-cost) the recording rules jazo-cost (ADR 0010), evaluated every minute:
// the hourly GPU price is that of jazo.yaml, and every reserved GPU is
// attributed to a tenant, _platform or _non_attribue, so the tenants' GPUs
// add up to the GPUs the ModelDeployments reserve; the tenant chat holds a
// share of the shared model it called. Nothing here reads the audit journal.
func costRules(t *testing.T, e *productEnv) {
	t.Helper()
	single := func(query string) (float64, string, bool) {
		s, err := promQuery(e.ctx, e.kc, query)
		if err != nil {
			return 0, err.Error(), false
		}
		if len(s) != 1 {
			return 0, fmt.Sprintf("%s: %d samples: %v", query, len(s), s), false
		}
		return s[0].value, fmt.Sprintf("%s = %v", query, s[0].value), true
	}
	ok, last := poll(e.ctx, metricsWait, 10*time.Second, func() (bool, string) {
		v, msg, ok := single("jazo:cost:gpu_hour")
		return ok && v == e2eGPUHour, msg
	})
	if !ok {
		t.Errorf("(g-cost) jazo:cost:gpu_hour: want %v after %s: %s", e2eGPUHour, metricsWait, last)
	} else {
		t.Logf("(g-cost) %s", last)
	}
	ok, last = poll(e.ctx, metricsWait, 10*time.Second, func() (bool, string) {
		tenants, msgT, okT := single("sum(jazo:gpu_allocated:tenant)")
		reserved, msgR, okR := single("sum(jazo_modeldeployment_gpu_allocated)")
		msg := msgT + "; " + msgR
		return okT && okR && reserved > 0 && math.Abs(tenants-reserved) < 1e-9, msg
	})
	if !ok {
		t.Errorf("(g-cost) GPUs attributed to tenants differ from the reserved GPUs after %s: %s", metricsWait, last)
	} else {
		t.Logf("(g-cost) %s", last)
	}
	// The tenant chat called the shared model in (c2) and (a), less than an
	// hour ago: it holds a share of it (Prometheus only, not the journal).
	share := fmt.Sprintf(`jazo:gpu_allocated:tenant{tenant=%q}`, chatTeam)
	ok, last = poll(e.ctx, metricsWait, 10*time.Second, func() (bool, string) {
		v, msg, ok := single(share)
		return ok && v > 0, msg
	})
	if !ok {
		t.Errorf("(g-cost) %s: want a positive share after %s: %s", share, metricsWait, last)
		return
	}
	t.Logf("(g-cost) %s", last)
}

// (a) a chat call with the key of a tenant and an end user gives one entry,
// whose id is returned ("" when there is none).
func auditSuccess(t *testing.T, e *productEnv, lk lokiClient, key, alias string) string {
	t.Helper()
	r, err := chatWith(e.ctx, e.hc, e.apiURL, key, modelAlias, 16, map[string]string{customerHeader: auditEndUser})
	if err != nil || r.Status != http.StatusOK || r.ID == "" {
		t.Errorf("(a) chat %s with the chat key: want 200 and an id, got %v %s", modelAlias, err, redact(r.String(), key))
		return ""
	}
	s0 := time.Now()
	ent, stream, ok := lk.waitEntry(e.ctx, r.ID, auditWait)
	if !ok {
		t.Errorf("(a) no audit entry with id %s within %s", r.ID, auditWait)
		return ""
	}
	t.Logf("(a) audit entry of %s in Loki after %s: %s", r.ID, time.Since(s0).Round(time.Second), ent.raw)
	checkEntryKeys(t, "(a)", ent)
	for k, want := range map[string]string{
		"tenant": chatTeam, "key": alias, "model": modelAlias, "status": "success", "end_user": auditEndUser,
	} {
		if got := ent.str(k); got != want {
			t.Errorf("(a) entry %s = %q, want %q", k, got, want)
		}
	}
	if ent.num("prompt_tokens") <= 0 || ent.num("completion_tokens") <= 0 {
		t.Errorf("(a) entry tokens prompt %v completion %v, want both > 0", ent.fields["prompt_tokens"], ent.fields["completion_tokens"])
	}
	if stream["tenant"] != chatTeam || stream["status"] != "success" || stream["service_name"] != "jazo-audit" {
		t.Errorf("(a) stream labels %v, want tenant=%s status=success service_name=jazo-audit", stream, chatTeam)
	}
	// One entry per call: a retried post (e.g. the collector closing the
	// connection after writing to Loki) would show here a few seconds later.
	time.Sleep(15 * time.Second)
	if res, err := lk.query(e.ctx, `{service_name="jazo-audit"} |= "`+r.ID+`"`, 100); err != nil {
		t.Errorf("(a) count of the entries of %s: %v", r.ID, err)
	} else if n := countID(res, r.ID); n != 1 {
		t.Errorf("(a) %d entries with id %s, want 1", n, r.ID)
	}
	names, err := lk.labelNames(e.ctx)
	if err != nil {
		t.Errorf("(a) Loki label names: %v", err)
	} else if !slices.Equal(names, auditLabels) {
		t.Errorf("(a) Loki index labels %v, want exactly %v", names, auditLabels)
	}
	return r.ID
}

// (b) a prompt carrying a canary, sent with the client header asking LiteLLM
// not to redact it, gives an entry, and the canary is nowhere in Loki.
// LiteLLM ignores that header and redacts the messages before export, so on
// the cluster the canary never reaches the collector: this step proves the
// end-to-end absence, not the collector's filter, which test/audit proves on
// the pinned image (integration tag, Docker).
func auditCanaryAbsent(t *testing.T, e *productEnv, lk lokiClient, key string) {
	t.Helper()
	prompt := "Répète exactement ce mot : " + auditCanary
	r, err := chatPrompt(e.ctx, e.hc, e.apiURL, key, modelAlias, prompt, 32, map[string]string{
		customerHeader:                      auditEndUser,
		"litellm-disable-message-redaction": "true",
	})
	if err != nil || r.Status != http.StatusOK || r.ID == "" {
		t.Errorf("(b) chat with the canary: want 200 and an id, got %v %s", err, redact(r.String(), key))
		return
	}
	t.Logf("(b) answer to the canary prompt: %q (canary echoed: %t)", r.Reply, strings.Contains(r.Reply, auditCanary))
	ent, _, ok := lk.waitEntry(e.ctx, r.ID, auditWait)
	if !ok {
		t.Errorf("(b) no audit entry with id %s within %s", r.ID, auditWait)
		return
	}
	checkEntryKeys(t, "(b)", ent)
	// Every stream, every label value, every line and its structured
	// metadata of the window: the whole of Loki, not only the journal.
	names, err := lk.labelNames(e.ctx)
	if err != nil || len(names) == 0 {
		t.Errorf("(b) Loki label names: %v (%v)", names, err)
		return
	}
	lines := 0
	for _, n := range names {
		vals, raw, err := lk.labelValues(e.ctx, n)
		if err != nil {
			t.Errorf("(b) values of label %s: %v", n, err)
			continue
		}
		if strings.Contains(raw, auditCanary) {
			t.Errorf("(b) the canary is a value of label %s", n)
		}
		// One query per label, every stream carrying it: the union of
		// these selectors is every stream of Loki.
		res, err := lk.query(e.ctx, "{"+n+`=~".+"}`, lokiLimit)
		if err != nil {
			t.Errorf("(b) streams with label %s: %v", n, err)
			continue
		}
		if res.lines >= lokiLimit {
			t.Errorf("(b) streams with label %s: %d lines, the limit: the search may miss some", n, res.lines)
		}
		if strings.Contains(res.raw, auditCanary) {
			t.Errorf("(b) the canary %s is in Loki (streams with label %s)", auditCanary, n)
		}
		lines += res.lines
		filtered, err := lk.query(e.ctx, "{"+n+`=~".+"} |= "`+auditCanary+`"`, lokiLimit)
		if err != nil {
			t.Errorf("(b) search of the canary in streams with label %s: %v", n, err)
		} else if filtered.lines != 0 {
			t.Errorf("(b) the canary %s is in %d lines of Loki (label %s)", auditCanary, filtered.lines, n)
		}
		t.Logf("(b) label %s: %d values, %d lines read, canary absent", n, len(vals), res.lines)
	}
	t.Logf("(b) canary %s searched in %d labels and %d lines of the last %s: absent", auditCanary, len(names), lines, auditWindow)
}

// auditCollectorToken checks that the collector refuses a post without the
// token, or with the literal reference ${env:JAZO_AUDIT_TOKEN} that it would
// require if Flux did not substitute its configuration.
func auditCollectorToken(t *testing.T, e *productEnv) {
	t.Helper()
	col, stop, err := portForward(e.ctx, e.kubeconfig, auditNS, "svc/"+collectorName, 8088)
	if err != nil {
		t.Errorf("port-forward to the collector: %v", err)
		return
	}
	defer stop()
	body := `{"id":"e2e-forged","status":"success","model_group":"forged"}`
	for _, tc := range []struct{ name, token string }{
		{"without token", ""},
		{"with the literal ${env:JAZO_AUDIT_TOKEN}", "${env:JAZO_AUDIT_TOKEN}"},
		{"with $${env:JAZO_AUDIT_TOKEN}", "$${env:JAZO_AUDIT_TOKEN}"},
	} {
		st, err := postAudit(e.ctx, col, tc.token, body)
		switch {
		case err != nil:
			t.Errorf("collector POST %s: %v", tc.name, err)
		case st != http.StatusUnauthorized:
			t.Errorf("collector POST %s: status %d, want 401", tc.name, st)
		default:
			t.Logf("collector POST %s: 401", tc.name)
		}
	}
}

// postAudit posts body to the collector at base with the token header when
// token is not empty, and returns the status.
func postAudit(ctx context.Context, base, token, body string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/audit", strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	if token != "" {
		req.Header.Set(auditTokenName, token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// (d) calls refused by the gateway or the engine: which ones leave an entry
// (status=failure). Each call carries a marker of its own (requested model or
// end user) to find its entry.
func auditFailures(t *testing.T, e *productEnv, lk lokiClient, key string) {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	long := strings.Repeat("mot ", refusedWords)
	cases := []struct {
		name, key, model, prompt, endUser, marker string
		// wantEntry: the case leaves an entry with status=failure.
		wantEntry bool
	}{
		{name: "invalid key", key: "sk-e2e-invalid-" + ts, model: "e2e-badkey-" + ts, prompt: defaultPrompt,
			endUser: "badkey-" + ts + "@jazo.local", marker: "e2e-badkey-" + ts, wantEntry: true},
		{name: "unknown model", key: key, model: "e2e-unknown-" + ts, prompt: defaultPrompt,
			endUser: "unknown-" + ts + "@jazo.local", marker: "e2e-unknown-" + ts, wantEntry: true},
		{name: "refused by the engine (prompt longer than the context)", key: key, model: modelAlias, prompt: long,
			endUser: "refused-" + ts + "@jazo.local", marker: "refused-" + ts + "@jazo.local", wantEntry: true},
	}
	var found []foundEntry
	for _, c := range cases {
		r, err := chatPrompt(e.ctx, e.hc, e.apiURL, c.key, c.model, c.prompt, 16, map[string]string{customerHeader: c.endUser})
		if err != nil {
			t.Errorf("(d) %s: %v", c.name, err)
			continue
		}
		if r.Status == http.StatusOK {
			t.Errorf("(d) %s: status 200, want a refusal", c.name)
			continue
		}
		t.Logf("(d) %s: status %d", c.name, r.Status)
		// One wait per case; a case without entry waits the whole bound.
		res, stream, ok := lk.waitMarker(e.ctx, c.marker, auditWait)
		switch {
		case ok && !c.wantEntry:
			t.Errorf("(d) %s: unexpected audit entry %s", c.name, res.raw)
		case !ok && c.wantEntry:
			t.Errorf("(d) %s: no audit entry carrying %s within %s", c.name, c.marker, auditWait)
		case !ok:
			t.Logf("(d) %s: no audit entry (as documented in docs/j3a-reste-a-faire.md)", c.name)
		default:
			t.Logf("(d) %s: audit entry %s", c.name, res.raw)
			checkEntryKeys(t, "(d) "+c.name, res)
			if res.str("status") != "failure" || res.str("error_code") == "" || res.str("error_class") == "" {
				t.Errorf("(d) %s: entry status %q error_code %q error_class %q, want failure and both error fields",
					c.name, res.str("status"), res.str("error_code"), res.str("error_class"))
			}
			if stream["status"] != "failure" {
				t.Errorf("(d) %s: stream label status=%q, want failure", c.name, stream["status"])
			}
			found = append(found, foundEntry{c.name, c.marker, res.str("id")})
		}
	}
	// One entry per call, as in (a): a retried post would show here a few
	// seconds later.
	if len(found) == 0 {
		return
	}
	time.Sleep(15 * time.Second)
	for _, f := range found {
		res, err := lk.query(e.ctx, `{service_name="jazo-audit"} |= "`+f.marker+`"`, 100)
		if err != nil {
			t.Errorf("(d) %s: count of the entries: %v", f.name, err)
		} else if n := countID(res, f.id); n != 1 {
			t.Errorf("(d) %s: %d entries with id %s, want 1", f.name, n, f.id)
		}
	}
}

// foundEntry is the entry found for one refused call of (d).
type foundEntry struct{ name, marker, id string }

// (c) the collector at zero replicas: the gateway keeps answering; the
// collector is then restored.
func auditCollectorDown(t *testing.T, e *productEnv, key string) {
	t.Helper()
	ctx := e.ctx
	scale := func(n int) error {
		out, err := kubectl(context.Background(), e.kubeconfig, "-n", auditNS, "scale", "deployment/"+collectorName, "--replicas="+strconv.Itoa(n))
		if err != nil {
			return fmt.Errorf("%v: %s", err, out)
		}
		return nil
	}
	if err := scale(0); err != nil {
		t.Errorf("(c) scale the collector to 0: %v", err)
		return
	}
	defer func() {
		if err := scale(1); err != nil {
			t.Errorf("(c) restore the collector: %v", err)
			return
		}
		if out, err := runOut(context.Background(), 4*time.Minute, "", "kubectl", "--kubeconfig", e.kubeconfig, "-n", auditNS,
			"rollout", "status", "deployment/"+collectorName, "--timeout=3m"); err != nil {
			t.Errorf("(c) collector not restored: %v: %s", err, out)
			return
		}
		t.Log("(c) collector restored (1 replica ready)")
	}()
	if ok, last := poll(ctx, 2*time.Minute, 3*time.Second, func() (bool, string) {
		out, err := kubectl(ctx, e.kubeconfig, "-n", auditNS, "get", "pods", "-l", "app.kubernetes.io/instance="+collectorName, "-o", "name")
		if err != nil {
			return false, err.Error()
		}
		return out == "", "pods: " + out
	}); !ok {
		t.Errorf("(c) collector pods still present 2m after scaling to 0; last: %s", last)
		return
	}
	s0 := time.Now()
	r, err := chatWith(ctx, e.hc, e.apiURL, key, modelAlias, 16, map[string]string{customerHeader: auditEndUser})
	switch {
	case err != nil:
		t.Errorf("(c) chat with the collector down: %v", err)
	case r.Status != http.StatusOK:
		t.Errorf("(c) chat with the collector down: want 200, got %s", redact(r.String(), key))
	default:
		t.Logf("(c) chat with the collector down: 200 in %s", time.Since(s0).Round(time.Millisecond))
	}
}

// (e) jazo audit reads the journal through its own port-forward, with the
// NetworkPolicies of components/audit in place; jazo audit erase removes the
// entries of the tenant chat (a) and of no other, here the tenant of the
// admin key (b); erasing a tenant without entries succeeds.
func auditErase(t *testing.T, e *productEnv, lk lokiClient, idA string) {
	t.Helper()
	if idA == "" {
		t.Error("(e) no entry from (a): erasure not checked")
		return
	}
	window := "--since=" + auditWindow.String()
	got, err := e.auditCLI(t, "--tenant", chatTeam, window, "-o", "json")
	switch {
	case err != nil:
		t.Errorf("(e) jazo audit --tenant %s: %v", chatTeam, err)
		return
	case !hasEntry(got, idA):
		t.Errorf("(e) jazo audit --tenant %s: %d entries, none with the id %s of (a)", chatTeam, len(got), idA)
		return
	}
	t.Logf("(e) jazo audit --tenant %s: %d entries, including %s of (a)", chatTeam, len(got), idA)
	if out, err := runOut(e.ctx, time.Minute, e.root, e.bin, "audit", "--tenant", `a"} or {tenant=~".+`, "--cluster", clusterName); err == nil ||
		!strings.Contains(out, "valeur de --tenant invalide") {
		t.Errorf("(e) jazo audit with a hostile --tenant: want a refusal, got %v: %s", err, out)
	}

	// (b): an entry of another tenant, by the admin key.
	r, err := chatWith(e.ctx, e.hc, e.apiURL, e.adminKey, modelAlias, 16, nil)
	if err != nil || r.Status != http.StatusOK || r.ID == "" {
		t.Errorf("(e) chat with the admin key: want 200 and an id, got %v %s", err, redact(r.String(), e.adminKey))
		return
	}
	entB, _, ok := lk.waitEntry(e.ctx, r.ID, auditWait)
	if !ok {
		t.Errorf("(e) no audit entry with id %s (admin key) within %s", r.ID, auditWait)
		return
	}
	idB, tenantB := r.ID, entB.str("tenant")
	if tenantB == "" || tenantB == chatTeam {
		t.Errorf("(e) entry of the admin key has tenant %q, want another tenant than %s", tenantB, chatTeam)
		return
	}

	// Entries up to cut are erased; a later call of the tenant chat (none is
	// expected) would not be.
	cut := time.Now().Add(-5 * time.Second).UTC().Truncate(time.Second)
	forced0, err := lk.forcedFlushes(e.ctx)
	if err != nil {
		t.Errorf("(e) Loki metrics before the erasure: %v", err)
	}
	out, err := e.jazo(t, 2*time.Minute, "audit", "erase", "--tenant", chatTeam, "--yes")
	if err != nil || !strings.Contains(out, "Effacement demandé pour « "+chatTeam+" »") {
		t.Errorf("(e) jazo audit erase --tenant %s: %v", chatTeam, err)
		return
	}
	// The erasure forced the write of the chunks in memory (Task 8b): the
	// entries of (a) and (b) are in memory, so at least one chunk is written.
	if ok, last := poll(e.ctx, time.Minute, 5*time.Second, func() (bool, string) {
		n, err := lk.forcedFlushes(e.ctx)
		if err != nil {
			return false, err.Error()
		}
		return n > forced0, fmt.Sprintf("%v forced flushes, %v before", n, forced0)
	}); !ok {
		t.Errorf("(e) jazo audit erase forced no write of the chunks in memory: %s", last)
	} else {
		t.Logf("(e) jazo audit erase forced the write of the chunks in memory: %s", last)
	}
	s0 := time.Now()
	ok, last := poll(e.ctx, eraseWait, 15*time.Second, func() (bool, string) {
		got, err := e.auditCLI(t, "--tenant", chatTeam, window, "--until", cut.Format(time.RFC3339), "-o", "json")
		if err != nil {
			return false, err.Error()
		}
		return len(got) == 0, fmt.Sprintf("%d entries", len(got))
	})
	if !ok {
		t.Errorf("(e) entries of %s still listed %s after jazo audit erase; last: %s", chatTeam, eraseWait, last)
		return
	}
	t.Logf("(e) entries of %s gone from jazo audit %s after the erasure", chatTeam, time.Since(s0).Round(time.Second))
	// The witness: Loki itself answers no line of chat up to cut, and still
	// the entry of the other tenant.
	if res, err := lk.queryWindow(e.ctx, `{service_name="jazo-audit",tenant="`+chatTeam+`"}`, lokiLimit,
		time.Now().Add(-auditWindow), cut); err != nil {
		t.Errorf("(e) Loki lines of %s: %v", chatTeam, err)
	} else if res.lines != 0 {
		t.Errorf("(e) Loki still answers %d lines of %s after the erasure", res.lines, chatTeam)
	}
	if res, err := lk.query(e.ctx, `{service_name="jazo-audit"} |= "`+idB+`"`, 100); err != nil {
		t.Errorf("(e) Loki entry of %s: %v", tenantB, err)
	} else if countID(res, idB) != 1 {
		t.Errorf("(e) the entry %s of %s is gone from Loki: the erasure of %s reached another tenant", idB, tenantB, chatTeam)
	}
	if got, err := e.auditCLI(t, "--tenant", tenantB, window, "-o", "json"); err != nil || !hasEntry(got, idB) {
		t.Errorf("(e) jazo audit --tenant %s: want the entry %s, got %d entries (%v)", tenantB, idB, len(got), err)
	} else {
		t.Logf("(e) %s keeps its entries (%d, including %s)", tenantB, len(got), idB)
	}

	if out, err := e.jazo(t, 2*time.Minute, "audit", "erase", "--tenant", tenantNoEntry, "--yes"); err != nil ||
		!strings.Contains(out, "Effacement demandé pour « "+tenantNoEntry+" »") {
		t.Errorf("(e) jazo audit erase --tenant %s (no entry): %v", tenantNoEntry, err)
	}
}

// auditCLI runs jazo audit with args on the e2e cluster and decodes its JSON
// output (-o json).
func (e *productEnv) auditCLI(t *testing.T, args ...string) ([]audit.Entry, error) {
	t.Helper()
	args = append(append([]string{"audit"}, args...), "--cluster", clusterName)
	out, err := runOut(e.ctx, 2*time.Minute, e.root, e.bin, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, truncate(out))
	}
	var entries []audit.Entry
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		return nil, fmt.Errorf("decode jazo audit -o json: %w: %s", err, truncate(out))
	}
	return entries, nil
}

func hasEntry(entries []audit.Entry, id string) bool {
	return slices.ContainsFunc(entries, func(en audit.Entry) bool { return en.ID == id })
}

// logAuditMeasures logs the usage of the journal pods (sizing, Task 7).
func logAuditMeasures(t *testing.T, e *productEnv) {
	t.Helper()
	out, err := kubectl(e.ctx, e.kubeconfig, "top", "pod", "-n", auditNS, "-l", "app.kubernetes.io/instance in ("+lokiService+","+collectorName+")")
	if err != nil {
		t.Logf("measures: kubectl top pod -n %s: %v: %s", auditNS, err, out)
		return
	}
	logOutput(t, "measures (audit journal): ", out)
}

// checkEntryKeys checks that an entry holds audit fields only.
func checkEntryKeys(t *testing.T, step string, ent auditEntry) {
	t.Helper()
	for k := range ent.fields {
		if !slices.Contains(audit.Fields, k) {
			t.Errorf("%s: entry key %q is not an audit field: %s", step, k, ent.raw)
		}
	}
}

// portForward runs kubectl port-forward to port of target in namespace ns
// on a free local port and returns its base URL and a stop function.
func portForward(ctx context.Context, kubeconfig, ns, target string, port int) (string, func(), error) {
	pctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(pctx, "kubectl", "--kubeconfig", kubeconfig, "-n", ns, "port-forward", target, ":"+strconv.Itoa(port))
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return "", nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return "", nil, err
	}
	stop := func() {
		cancel()
		_ = cmd.Wait()
	}
	// "Forwarding from 127.0.0.1:54321 -> 3100"
	re := regexp.MustCompile(`Forwarding from 127\.0\.0\.1:(\d+) ->`)
	found := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if m := re.FindStringSubmatch(sc.Text()); m != nil {
				found <- m[1]
				break
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()
	select {
	case p := <-found:
		return "http://127.0.0.1:" + p, stop, nil
	case <-time.After(30 * time.Second):
		stop()
		return "", nil, fmt.Errorf("kubectl port-forward %s/%s: no local port within 30s: %s", ns, target, strings.TrimSpace(stderr.String()))
	}
}

// lokiClient queries Loki through a port forward.
type lokiClient struct {
	hc   *http.Client
	base string
}

// auditEntry is one line of the journal, decoded.
type auditEntry struct {
	raw    string
	fields map[string]any
}

func (a auditEntry) str(k string) string {
	s, _ := a.fields[k].(string)
	return s
}

func (a auditEntry) num(k string) float64 {
	f, _ := a.fields[k].(float64)
	return f
}

// queryResult is the answer of a query_range: the raw body (streams, their
// labels and structured metadata, lines) and the lines, with their stream.
type queryResult struct {
	raw     string
	lines   int
	entries []auditEntry
	streams []map[string]string
}

func (l lokiClient) get(ctx context.Context, path string, q url.Values) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := l.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d: %s", path, resp.StatusCode, truncate(string(raw)))
	}
	return raw, nil
}

// forcedFlushes reads loki_ingester_chunks_flushed_total{reason="forced"}
// on /metrics; the series exists only after a first forced flush (0 before).
func (l lokiClient) forcedFlushes(ctx context.Context) (float64, error) {
	raw, err := l.get(ctx, "/metrics", nil)
	if err != nil {
		return 0, err
	}
	for _, ln := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(ln, `loki_ingester_chunks_flushed_total{reason="forced"} `); ok {
			return strconv.ParseFloat(strings.TrimSpace(v), 64)
		}
	}
	return 0, nil
}

func (l lokiClient) window() url.Values {
	now := time.Now()
	return span(now.Add(-auditWindow), now.Add(time.Minute))
}

func span(start, end time.Time) url.Values {
	return url.Values{
		"start": {strconv.FormatInt(start.UnixNano(), 10)},
		"end":   {strconv.FormatInt(end.UnixNano(), 10)},
	}
}

// labelNames returns the index label names of the window, sorted.
func (l lokiClient) labelNames(ctx context.Context) ([]string, error) {
	raw, err := l.get(ctx, "/loki/api/v1/labels", l.window())
	if err != nil {
		return nil, err
	}
	var out struct {
		Data []string `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	sort.Strings(out.Data)
	return out.Data, nil
}

// labelValues returns the values of label name in the window and the raw answer.
func (l lokiClient) labelValues(ctx context.Context, name string) ([]string, string, error) {
	raw, err := l.get(ctx, "/loki/api/v1/label/"+url.PathEscape(name)+"/values", l.window())
	if err != nil {
		return nil, "", err
	}
	var out struct {
		Data []string `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, "", err
	}
	return out.Data, string(raw), nil
}

// query runs a LogQL log query over the window, newest first.
func (l lokiClient) query(ctx context.Context, logql string, limit int) (queryResult, error) {
	return l.queryRange(ctx, logql, limit, l.window())
}

// queryWindow runs a LogQL log query from start to end, newest first.
func (l lokiClient) queryWindow(ctx context.Context, logql string, limit int, start, end time.Time) (queryResult, error) {
	return l.queryRange(ctx, logql, limit, span(start, end))
}

func (l lokiClient) queryRange(ctx context.Context, logql string, limit int, q url.Values) (queryResult, error) {
	q.Set("query", logql)
	q.Set("limit", strconv.Itoa(limit))
	q.Set("direction", "backward")
	raw, err := l.get(ctx, "/loki/api/v1/query_range", q)
	if err != nil {
		return queryResult{}, err
	}
	var out struct {
		Data struct {
			Result []struct {
				Stream map[string]string `json:"stream"`
				Values [][]any           `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return queryResult{}, fmt.Errorf("decode query_range: %w", err)
	}
	res := queryResult{raw: string(raw)}
	for _, s := range out.Data.Result {
		for _, v := range s.Values {
			res.lines++
			if len(v) < 2 {
				continue
			}
			line, _ := v[1].(string)
			ent := auditEntry{raw: line}
			if json.Unmarshal([]byte(line), &ent.fields) == nil {
				res.entries = append(res.entries, ent)
				res.streams = append(res.streams, s.Stream)
			}
		}
	}
	return res, nil
}

// countID returns the number of entries of res whose id is id.
func countID(res queryResult, id string) int {
	n := 0
	for _, en := range res.entries {
		if en.str("id") == id {
			n++
		}
	}
	return n
}

// waitEntry waits for the journal entry whose id is id.
func (l lokiClient) waitEntry(ctx context.Context, id string, timeout time.Duration) (auditEntry, map[string]string, bool) {
	var ent auditEntry
	var stream map[string]string
	ok, _ := poll(ctx, timeout, 3*time.Second, func() (bool, string) {
		res, err := l.query(ctx, `{service_name="jazo-audit"} |= "`+id+`"`, 100)
		if err != nil {
			return false, err.Error()
		}
		for i, en := range res.entries {
			if en.str("id") == id {
				ent, stream = en, res.streams[i]
				return true, ""
			}
		}
		return false, fmt.Sprintf("%d lines", res.lines)
	})
	return ent, stream, ok
}

// waitMarker waits for a journal entry whose line carries marker.
func (l lokiClient) waitMarker(ctx context.Context, marker string, timeout time.Duration) (auditEntry, map[string]string, bool) {
	var ent auditEntry
	var stream map[string]string
	ok, _ := poll(ctx, timeout, 5*time.Second, func() (bool, string) {
		res, err := l.query(ctx, `{service_name="jazo-audit"} |= "`+marker+`"`, 100)
		if err != nil {
			return false, err.Error()
		}
		if len(res.entries) == 0 {
			return false, "no entry"
		}
		ent, stream = res.entries[0], res.streams[0]
		return true, ""
	})
	return ent, stream, ok
}
