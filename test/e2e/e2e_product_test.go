// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/kube"
)

const (
	tenantB = "demo-b"
	// Quota of demo-b: a few chat calls exceed it.
	tenantBQuota  = 400
	tenantBRaised = 100000
	// Served names of the local model (platform-core/models/local/qwen2-5-0-5b.yaml).
	modelAlias = "chat-default"
	modelName  = "qwen2.5-0.5b-instruct"

	// A block or an unblock shows within one scrape (<= 30 s), one operator
	// quota evaluation (60 s) and LiteLLM's in-memory key-auth cache (~60 s):
	// 150 s in the worst case, with margin.
	quotaWait = 240 * time.Second
	// Dedicated instance of demo-b deployed in (d), with its public alias.
	dedicatedName  = "qwen-b"
	dedicatedAlias = "chat-b"
	// The dedicated instance downloads its weights (~500 MB) on the runner.
	dedicatedDeadline = 6 * time.Minute
	// (c2) to (f) together (about 9 min on a green CI run before J3; 18 min
	// 45 s on the Mac on 15 November 2026, the journey of the console in
	// Chromium (c10), which deploys a dedicated instance, taking 2 min 45 s
	// of it), capped by the deadline of go test (productBudget).
	productMax = 40 * time.Minute
	// Room kept before the go test deadline for the cleanup and the
	// diagnostics (kubectl calls of one minute at most each).
	diagReserve     = 6 * time.Minute
	upgradeDeadline = 7 * time.Minute
	upToDateMax     = 3 * time.Minute
)

// productEnv is what the product sub-tests share.
type productEnv struct {
	root, bin  string
	kubeconfig string
	apiURL     string
	adminKey   string
	hc         *http.Client
	kc         *kube.Client
	// ctx bounds (c2) to (f) together (productBudget).
	ctx context.Context
	// keyB is the key of demo-b, set by (d); empty when (d) did not issue it.
	keyB string
	// chat is the state of the chat interface checks (e2e_chat_test.go).
	chat chatEnv
	// grafanaURL is the Grafana endpoint of the state (e2e_dashboards_test.go).
	grafanaURL string
	// scenario is what (c9) leaves to (c10) and (c11) (e2e_api_scenario_test.go).
	scenario scenarioState
	// grafanaSessions is what (g2) leaves to (h) (e2e_grafana_session_test.go).
	grafanaSessions *grafanaSessions
}

// jazo runs the CLI with --cluster jazo-e2e appended and logs its output,
// redacted of secrets.
func (e *productEnv) jazo(t *testing.T, deadline time.Duration, args ...string) (string, error) {
	t.Helper()
	args = append(args, "--cluster", clusterName)
	out, err := runOut(e.ctx, deadline, e.root, e.bin, args...)
	logOutput(t, "jazo "+args[0]+" "+args[1]+": ", out)
	return out, err
}

// productSteps runs the product layer scenario after the installs: the chat
// interface (c2), the delivery of jazo-api (c3), the audit journal (g), the Grafana views and alerts (g2), a second tenant with a quota and a model allow-list (d), an
// upgrade (e) and its effect on the chat SSO (e2), the deletion of the
// tenant (f), the acceptance run of a client (v, jazo verify --full), and
// last the end of a Grafana session after its Keycloak session (h, opened
// in g2: it waits out the token lifespan).
func productSteps(t *testing.T, e *productEnv) {
	start := time.Now()
	budget := productBudget(t)
	// A hang fails the remaining steps through their context instead of
	// reaching the go test timeout, so cleanup and diagnostics still run.
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	e.ctx = ctx
	// The dedicated users of (g2-h) when (h) did not delete them.
	defer func() { e.grafanaSessions.cleanup(t) }()
	for _, s := range []struct {
		name string
		fn   func(*testing.T, *productEnv)
	}{
		{"c2_chat_interface", chatInterface},
		{"c3_api_delivered", apiDelivered},
		{"c4_console_identity", consoleIdentity},
		{"c5_api_reads", apiReads},
		{"c6_api_keys", apiKeys},
		{"c7_api_audit_metrics", apiAuditMetrics},
		{"c8_spend_log_retention", spendLogRetention},
		{"c9_api_scenario", apiScenario},
		{"c10_console_browser", consoleBrowser},
		{"c11_api_tenant_deletion", apiScenarioDeletion},
		{"g_audit", auditJournal},
		{"g2_dashboards", grafanaDashboards},
		{"d_second_tenant", secondTenant},
		{"e_upgrade", upgrade},
		{"e2_chat_after_upgrade", chatAfterUpgrade},
		{"f_tenant_deletion", tenantDeletion},
		{"v_verify", verifyAcceptance},
		{"h_grafana_session_end", grafanaSessionEnd},
	} {
		s0 := time.Now()
		t.Run(s.name, func(t *testing.T) { s.fn(t, e) })
		t.Logf("%s: %s", s.name, time.Since(s0).Round(time.Second))
		if ctx.Err() != nil {
			t.Fatalf("product steps (c2)-(f) exceeded %s during %s", budget, s.name)
		}
	}
	total := time.Since(start)
	t.Logf("product steps (c2)-(f): %s", total.Round(time.Second))
	if total > productMax {
		t.Errorf("product steps (c2)-(f) took %s, limit %s", total.Round(time.Second), productMax)
	}
}

// productBudget returns productMax, shortened so that the steps end
// diagReserve before the deadline of go test (-timeout, E2E_TIMEOUT): the
// diagnostics are always written before the test binary is killed.
func productBudget(t *testing.T) time.Duration {
	dl, ok := t.Deadline()
	if !ok {
		return productMax
	}
	left := time.Until(dl) - diagReserve
	if left >= productMax {
		return productMax
	}
	if left < time.Minute {
		left = time.Minute
	}
	t.Logf("product steps (c2)-(f): budget shortened from %s to %s by the go test deadline", productMax, left.Round(time.Second))
	return left
}

// (d) second tenant demo-b with a 400-token quota and only chat-default allowed.
func secondTenant(t *testing.T, e *productEnv) {
	ctx := e.ctx
	if _, err := e.jazo(t, 3*time.Minute, "tenant", "create", tenantB,
		"--token-quota", fmt.Sprint(tenantBQuota), "--models", modelAlias, "--display-name", "Démo B"); err != nil {
		t.Fatalf("jazo tenant create %s: %v", tenantB, err)
	}
	out, err := runOut(ctx, 3*time.Minute, e.root, e.bin, "key", "create", "app", "--tenant", tenantB, "--cluster", clusterName)
	key, perr := issuedKey(out)
	logOutput(t, "jazo key create: ", out, key)
	if err != nil {
		t.Fatalf("jazo key create app: %v", err)
	}
	if perr != nil {
		t.Fatal(perr)
	}
	e.keyB = key

	// Allowed model: 200 and a reply.
	r, err := chat(ctx, e.hc, e.apiURL, key, modelAlias, 32)
	if err != nil {
		t.Fatalf("chat %s with the %s key: %v", modelAlias, tenantB, err)
	}
	if r.Status != http.StatusOK || strings.TrimSpace(r.Reply) == "" {
		t.Fatalf("chat %s with the %s key: want 200 and a reply, got %s", modelAlias, tenantB, r)
	}
	t.Logf("chat %s (%s): %d tokens, reply %q", modelAlias, tenantB, r.Tokens, r.Reply)

	// Model outside allowedModels: refused.
	r, err = chat(ctx, e.hc, e.apiURL, key, modelName, 16)
	switch {
	case err != nil:
		t.Errorf("chat %s with the %s key: %v", modelName, tenantB, err)
	case r.Status < 400:
		t.Errorf("chat %s (not allowed for %s): want status >= 400, got %s", modelName, tenantB, r)
	case strings.Contains(r.Body, key):
		t.Errorf("refusal body of %s contains the key", modelName)
	default:
		t.Logf("chat %s (not allowed): %s", modelName, r)
	}

	dedicatedModel(t, e, key)

	// Usage is increase() of a LiteLLM counter: tokens spent before Prometheus
	// first scraped the demo-b series do not count. Wait for the series, then
	// count the traffic from there.
	series := fmt.Sprintf(`litellm_total_tokens_metric_total{team=%q}`, tenantB)
	if ok, last := poll(ctx, 2*time.Minute, 5*time.Second, func() (bool, string) {
		ok, err := promHasSeries(ctx, e.kc, series)
		if err != nil {
			return false, "error: " + err.Error()
		}
		return ok, "no result"
	}); !ok {
		t.Logf("warning: prometheus has no series %s after 2m (%s); generating traffic anyway", series, last)
	}
	spent, blockedEarly := 0, false
	for i := 0; spent <= tenantBQuota; i++ {
		if i >= 30 {
			t.Fatalf("traffic: only %d tokens after %d calls", spent, i)
		}
		r, err := chat(ctx, e.hc, e.apiURL, key, modelAlias, 64)
		if err != nil {
			t.Fatalf("traffic: %v", err)
		}
		if blockedAnswer(r) {
			// Prometheus counted more than this loop (e.g. the earlier calls).
			t.Logf("traffic: blocked after %d tokens of this loop: %s", spent, r)
			blockedEarly = true
			break
		}
		if r.Status != http.StatusOK {
			t.Fatalf("traffic: call %d refused before %d tokens: %s", i+1, tenantBQuota, r)
		}
		spent += r.Tokens
	}
	t.Logf("traffic: %d tokens spent by %s (quota %d)", spent, tenantB, tenantBQuota)

	// Blocked within quotaWait. Each poll is itself traffic, so the usage
	// keeps growing until Prometheus and the operator catch up.
	s0 := time.Now()
	ok, last := poll(ctx, quotaWait, 5*time.Second, func() (bool, string) {
		if blockedEarly {
			return true, "blocked during the traffic"
		}
		r, err := chat(ctx, e.hc, e.apiURL, key, modelAlias, 16)
		if err != nil {
			return false, err.Error()
		}
		return blockedAnswer(r), r.String()
	})
	if !ok {
		t.Fatalf("%s not blocked after %s; last answer: %s", tenantB, quotaWait, last)
	}
	t.Logf("%s blocked after %s: %s", tenantB, time.Since(s0).Round(time.Second), last)

	// jazo status shows the block. The column value is
	// « bloqué (quota atteint) » (internal/cli/status.go, printProduct); the
	// header is « BLOQUÉ » and the other value « non ».
	if ok, last := poll(ctx, time.Minute, 5*time.Second, func() (bool, string) {
		out, err := runOut(ctx, 2*time.Minute, e.root, e.bin, "status", "--cluster", clusterName)
		if err != nil {
			t.Logf("jazo status: %v", err)
		}
		ok := strings.Contains(out, "bloqué (quota atteint)")
		if ok {
			logOutput(t, "jazo status: ", out)
		}
		return ok, redact(statusTenants(out))
	}); !ok {
		t.Errorf("jazo status does not show « bloqué » for %s after 1m; Locataires:\n%s", tenantB, last)
	}

	// `jazo tenant create` does not update an existing tenant: raise the quota on the CR.
	patch := fmt.Sprintf(`{"spec":{"tokenQuotaPerMonth":%d}}`, tenantBRaised)
	if out, err := kubectl(ctx, e.kubeconfig, "patch", "tenant", tenantB, "--type", "merge", "-p", patch); err != nil {
		t.Fatalf("kubectl patch tenant %s: %v: %s", tenantB, err, out)
	}
	s0 = time.Now()
	ok, last = poll(ctx, quotaWait, 5*time.Second, func() (bool, string) {
		r, err := chat(ctx, e.hc, e.apiURL, key, modelAlias, 16)
		if err != nil {
			return false, err.Error()
		}
		return r.Status == http.StatusOK, r.String()
	})
	if !ok {
		t.Fatalf("%s still refused %s after raising its quota to %d; last answer: %s", tenantB, quotaWait, tenantBRaised, last)
	}
	t.Logf("%s unblocked after %s", tenantB, time.Since(s0).Round(time.Second))

	out, err = e.jazo(t, time.Minute, "tenant", "list")
	if err != nil {
		t.Errorf("jazo tenant list: %v", err)
	} else if !tableHasRow(out, tenantB) {
		t.Errorf("jazo tenant list does not list %s", tenantB)
	}
}

// dedicatedModel deploys a dedicated instance for demo-b, whose pod sits
// behind the default-deny policy of tenant-demo-b and downloads its weights
// through the <name>-download policy, chats with the demo-b key on its alias
// (the key inherits the allowed models, updated in place), then deletes it.
func dedicatedModel(t *testing.T, e *productEnv, key string) {
	ctx := e.ctx
	ns := "tenant-" + tenantB
	s0 := time.Now()
	out, err := e.jazo(t, dedicatedDeadline, "model", "deploy", modelName,
		"--tenant", tenantB, "--name", dedicatedName, "--alias", dedicatedAlias)
	// Delete whatever was applied, so the instance does not hold runner memory.
	defer func() {
		if _, err := e.jazo(t, 3*time.Minute, "model", "delete", dedicatedName, "--tenant", tenantB); err != nil {
			t.Errorf("jazo model delete %s: %v", dedicatedName, err)
		}
	}()
	if err != nil {
		t.Errorf("jazo model deploy %s --tenant %s: %v", modelName, tenantB, err)
		return
	}
	if !strings.Contains(out, "prêt") && !strings.Contains(out, "phase") {
		t.Errorf("jazo model deploy output has neither « prêt » nor the phase:\n%s", out)
	}
	// Ready is reported once the workload is applied and registered: the
	// download may still run. Wait for Running within the deploy deadline.
	ok, last := poll(ctx, dedicatedDeadline-time.Since(s0), 10*time.Second, func() (bool, string) {
		phase, err := kubectl(ctx, e.kubeconfig, "get", "modeldeployment", dedicatedName, "-n", ns, "-o", "jsonpath={.status.phase}")
		if err != nil {
			return false, err.Error()
		}
		return phase == "Running", "phase " + phase
	})
	if !ok {
		t.Errorf("%s/%s not Running within %s (download blocked by the network policies?); last: %s", ns, dedicatedName, dedicatedDeadline, last)
		return
	}
	t.Logf("%s/%s Running after %s", ns, dedicatedName, time.Since(s0).Round(time.Second))
	logNodeAllocation(t, e, "with "+dedicatedName+" Running")
	ok, last = poll(ctx, 120*time.Second, 5*time.Second, func() (bool, string) {
		r, err := chat(ctx, e.hc, e.apiURL, key, dedicatedAlias, 16)
		if err != nil {
			return false, err.Error()
		}
		return r.Status == http.StatusOK, r.String()
	})
	if !ok {
		t.Errorf("chat %s with the %s key: no 200 within 120s; last answer: %s", dedicatedAlias, tenantB, last)
		return
	}
	t.Logf("chat %s (%s): 200", dedicatedAlias, tenantB)
	// Review Focus 1: the chat key cannot use the models of demo-b.
	chatKeyRefusesTenantModel(t, e, dedicatedAlias, tenantB+"/"+modelName)
}

// blockedAnswer reports whether r is LiteLLM refusing a blocked team: a 4xx
// whose body mentions the block or the budget.
func blockedAnswer(r chatResult) bool {
	body := strings.ToLower(r.Body)
	return is4xx(r.Status) && (strings.Contains(body, "blocked") || strings.Contains(body, "budget"))
}

// rootRevision returns status.lastAppliedRevision of the jazo-root Kustomization.
func rootRevision(ctx context.Context, t *testing.T, kubeconfig string) string {
	t.Helper()
	out, err := kubectl(ctx, kubeconfig, "-n", "flux-system", "get", "kustomization", "jazo-root",
		"-o", "jsonpath={.status.lastAppliedRevision}")
	if err != nil || out == "" {
		t.Fatalf("read jazo-root lastAppliedRevision: %v: %q", err, out)
	}
	return out
}

// digest returns the sha256:... part of a Flux OCI revision (<tag>@sha256:...).
func digest(rev string) string {
	_, d, _ := strings.Cut(rev, "@")
	return d
}

// (e) upgrade to a modified copy of platform-core.
func upgrade(t *testing.T, e *productEnv) {
	ctx := e.ctx
	dir := filepath.Join(t.TempDir(), "platform-core")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(e.root, "platform-core"))); err != nil {
		t.Fatalf("copy platform-core: %v", err)
	}
	md := filepath.Join(dir, "models", "local", "qwen2-5-0-5b.yaml")
	b, err := os.ReadFile(md)
	if err != nil {
		t.Fatal(err)
	}
	const anchor = "  namespace: jazo-models\n"
	if !strings.Contains(string(b), anchor) {
		t.Fatalf("%s: no %q to annotate", md, anchor)
	}
	b = []byte(strings.Replace(string(b), anchor, anchor+"  annotations:\n    jazo.ai/e2e: \"1\"\n", 1))
	if err := os.WriteFile(md, b, 0o644); err != nil {
		t.Fatal(err)
	}

	// An API write to default just before the upgrade: the upgrade must not
	// undo it (J3b final review, I2).
	wroteQuota := apiPatchDefaultQuota(t, e)

	before := rootRevision(ctx, t, e.kubeconfig)
	s0 := time.Now()
	out, err := e.jazo(t, upgradeDeadline, "upgrade", "--platform-core-dir", dir)
	t.Logf("upgrade: %s", time.Since(s0).Round(time.Second))
	if err != nil {
		t.Fatalf("jazo upgrade: %v", err)
	}
	// « Révision : <from> → <to> » (internal/installer/upgrade.go, Upgrade).
	if !strings.Contains(out, "Révision : ") {
		t.Errorf("jazo upgrade output has no « Révision : »")
	}
	after := rootRevision(ctx, t, e.kubeconfig)
	t.Logf("jazo-root revision: %s -> %s", before, after)
	if digest(after) == "" || digest(after) == digest(before) {
		t.Errorf("jazo-root digest unchanged by the upgrade: %s -> %s", before, after)
	}
	if out, err := kubectl(ctx, e.kubeconfig, "-n", "jazo-models", "get", "modeldeployment", "qwen2-5-0-5b",
		"-o", `jsonpath={.metadata.annotations.jazo\.ai/e2e}`); err != nil || out != "1" {
		t.Errorf("ModelDeployment qwen2-5-0-5b lacks the upgrade annotation: %v: %q", err, out)
	}

	if wroteQuota {
		checkDefaultKeptAPIWrite(t, e)
	}

	// The admin key still works.
	ok, last := poll(ctx, time.Minute, 5*time.Second, func() (bool, string) {
		r, err := chat(ctx, e.hc, e.apiURL, e.adminKey, modelAlias, 16)
		if err != nil {
			return false, err.Error()
		}
		return r.Status == http.StatusOK, r.String()
	})
	if !ok {
		t.Errorf("admin chat after the upgrade: %s", last)
	}

	// jazo-api still answers an administrator (J3b, c9).
	afterUpgradeAPI(t, e)

	// Same content again: « plateforme déjà à jour (…) » (internal/installer/upgrade.go).
	s0 = time.Now()
	out, err = e.jazo(t, upToDateMax, "upgrade", "--platform-core-dir", dir)
	t.Logf("second upgrade: %s", time.Since(s0).Round(time.Second))
	if err != nil {
		t.Fatalf("second jazo upgrade: %v", err)
	}
	if !strings.Contains(out, "déjà à jour") {
		t.Errorf("second jazo upgrade did not report « déjà à jour »")
	}
}

// (f) deletion of demo-b: namespace removed, key revoked.
func tenantDeletion(t *testing.T, e *productEnv) {
	if e.keyB == "" {
		t.Skip("no demo-b key: (d) failed before issuing it")
	}
	ctx := e.ctx
	if _, err := e.jazo(t, 5*time.Minute, "tenant", "delete", tenantB, "--yes"); err != nil {
		t.Fatalf("jazo tenant delete %s: %v", tenantB, err)
	}
	ns := "tenant-" + tenantB
	out, err := kubectl(ctx, e.kubeconfig, "get", "namespace", ns, "-o", "jsonpath={.status.phase}")
	var ee *exec.ExitError
	switch {
	case err != nil && errors.As(err, &ee) && strings.Contains(out, "NotFound"):
		t.Logf("namespace %s deleted", ns)
	case err == nil && out == "Terminating":
		t.Logf("namespace %s terminating", ns)
	default:
		t.Errorf("namespace %s neither gone nor terminating: %v: %q", ns, err, out)
	}

	ok, last := poll(ctx, time.Minute, 5*time.Second, func() (bool, string) {
		r, err := chat(ctx, e.hc, e.apiURL, e.keyB, modelAlias, 16)
		if err != nil {
			return false, err.Error()
		}
		return is4xx(r.Status), r.String()
	})
	if !ok {
		t.Errorf("%s key still accepted 1m after the tenant deletion: %s", tenantB, last)
	} else {
		t.Logf("%s key refused: %s", tenantB, last)
	}

	out, err = e.jazo(t, time.Minute, "tenant", "list")
	if err != nil {
		t.Errorf("jazo tenant list: %v", err)
	} else if tableHasRow(out, tenantB) {
		t.Errorf("jazo tenant list still lists %s", tenantB)
	}
}
