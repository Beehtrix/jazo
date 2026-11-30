// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

// End-to-end test of `jazo install` and of the product layer on a real k3d
// cluster. With the default configuration it cannot coexist with a running
// `jazo` cluster (both bind host ports 8080/8443): E2E_CONFIG points at a
// copy of test/e2e/jazo.yaml with other ports.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/installer"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/state"
)

const (
	clusterName  = "jazo-e2e"
	registryName = "k3d-jazo-e2e-registry"
	// Acceptance criterion C1 (objective O1 of the specification): on a
	// developer machine, a first install on a fresh cluster reaches its first
	// model call in under 15 minutes. JAZO_E2E_FIRST_MAX (a Go duration)
	// relaxes it on slower hosts such as 2-vCPU CI runners; it never tightens
	// it.
	defaultFirstMax = 15 * time.Minute
	// The chat interface is not part of C1: the last step of `jazo install`
	// then waits for Open WebUI, at most chatReadyTimeout (6 minutes, see
	// internal/installer/chat_wait.go). The whole command is bounded by the sum.
	chatWaitMax = 6 * time.Minute
	// How often the first model call is tried while the first install runs.
	firstCallInterval = 5 * time.Second
	secondMax         = 5 * time.Minute
	// Hard deadlines of the jazo subprocess sit 2 minutes above the asserted limits.
	deadlineMargin = 2 * time.Minute
	secondDeadline = secondMax + deadlineMargin
)

// firstInstallMax returns the asserted limit of the first model call of the
// first install (criterion C1).
func firstInstallMax(t *testing.T) time.Duration {
	t.Helper()
	raw := os.Getenv("JAZO_E2E_FIRST_MAX")
	if raw == "" {
		return defaultFirstMax
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		t.Fatalf("JAZO_E2E_FIRST_MAX=%q: %v", raw, err)
	}
	if d < defaultFirstMax {
		t.Fatalf("JAZO_E2E_FIRST_MAX=%s is below the acceptance limit %s", d, defaultFirstMax)
	}
	t.Logf("JAZO_E2E_FIRST_MAX=%s: limit of the first model call relaxed from %s", d, defaultFirstMax)
	return d
}

// configPath returns the install configuration: E2E_CONFIG (absolute or
// relative to the repository root), by default test/e2e/jazo.yaml. The test
// reads every URL from the state, which derives them from this file.
func configPath() string {
	if c := os.Getenv("E2E_CONFIG"); c != "" {
		return c
	}
	return "test/e2e/jazo.yaml"
}

func repoRoot(t *testing.T) string {
	t.Helper()
	if r := os.Getenv("E2E_REPO_ROOT"); r != "" {
		return r
	}
	wd, err := os.Getwd() // go test runs in the package dir: <root>/test/e2e
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

// run executes a command with a deadline, streaming its output to the test log.
// Output goes through an io.Writer, so exec owns the pipe: when the deadline
// kills the process, WaitDelay closes the pipe even if a grandchild still
// holds it, and Wait cannot block forever.
func run(t *testing.T, deadline time.Duration, dir string, name string, args ...string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 10 * time.Second
	lw := &lineLogger{t: t}
	cmd.Stdout, cmd.Stderr = lw, lw
	err := cmd.Run()
	lw.flush()
	if ctx.Err() != nil {
		return fmt.Errorf("%s: délai de %s dépassé: %w", name, deadline, err)
	}
	return err
}

// lineLogger logs each complete line written to it.
type lineLogger struct {
	t       *testing.T
	pending string
}

func (l *lineLogger) Write(p []byte) (int, error) {
	l.pending += string(p)
	for {
		i := strings.IndexByte(l.pending, '\n')
		if i < 0 {
			return len(p), nil
		}
		l.t.Log(l.pending[:i])
		l.pending = l.pending[i+1:]
	}
}

func (l *lineLogger) flush() {
	if l.pending != "" {
		l.t.Log(l.pending)
		l.pending = ""
	}
}

func keep() bool { return os.Getenv("E2E_KEEP") == "1" }

// cleanup deletes the e2e cluster, registry and network, best effort.
func cleanup(t *testing.T) {
	for _, c := range [][]string{
		{"k3d", "cluster", "delete", clusterName},
		{"k3d", "registry", "delete", registryName},
		{"docker", "network", "rm", "k3d-" + clusterName}, // left behind by k3d, best effort
	} {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			t.Logf("cleanup %v: %v: %s", c, err, strings.TrimSpace(string(out)))
		}
	}
}

// dumpDiagnostics writes cluster state to E2E_DIAG_DIR (default ./e2e-diag),
// as soon as the kubeconfig exists (step 3 of the install).
func dumpDiagnostics(t *testing.T, root, kubeconfig string) {
	dir := os.Getenv("E2E_DIAG_DIR")
	if dir == "" {
		dir = filepath.Join(root, "e2e-diag")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Logf("diag: %v", err)
		return
	}
	if _, err := os.Stat(kubeconfig); err != nil {
		t.Logf("diag: no kubeconfig (%v), install did not reach the cluster", err)
		return
	}
	kc := func(args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", kubeconfig}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Sprintf("%s\n(error: %v)\n", out, err)
		}
		return string(out)
	}
	write := func(name, content string) {
		_ = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	}
	write("flux.txt", kc("get", "kustomizations,helmreleases", "-A", "-o", "wide"))
	// Node conditions (MemoryPressure, DiskPressure, PIDPressure, Ready),
	// allocated requests and limits, usage, and the runner host itself: to
	// tell a starved runner from a platform fault.
	write("node.txt", kc("describe", "nodes")+"\n=== kubectl top nodes\n"+kc("top", "nodes")+
		"\n=== kubectl top pods -A\n"+kc("top", "pods", "-A", "--sort-by=memory"))
	write("host.txt", hostInfo())
	pods := kc("get", "pods", "-A")
	write("pods.txt", pods)
	var logs strings.Builder
	for _, l := range strings.Split(pods, "\n")[1:] {
		f := strings.Fields(l)
		if len(f) < 4 || (f[3] == "Running" && ready(f[2])) || f[3] == "Completed" {
			continue
		}
		fmt.Fprintf(&logs, "=== %s/%s (%s)\n%s\n%s\n", f[0], f[1], f[3],
			kc("-n", f[0], "describe", "pod", f[1]),
			kc("-n", f[0], "logs", f[1], "--all-containers", "--tail=200"))
	}
	write("pod-logs.txt", redactDiag(logs.String()))
	write("events.txt", kc("get", "events", "-A", "--sort-by=.lastTimestamp"))
	// Product layer. The CRs carry no secret (an ApiKey only references its
	// Secret); Secrets are never dumped, nor the kubeconfig, and anything
	// shaped like a LiteLLM key or an api-key data line is redacted.
	write("product-crs.yaml", redactDiag(kc("get", "tenants,apikeys,modeldeployments", "-A", "-o", "yaml")))
	write("operator.log", redactDiag(kc("-n", "jazo-product", "logs", "deploy/jazo-operator", "--tail=200")))
	write("litellm.log", redactDiag(kc("-n", "jazo-gateway", "logs", "deploy/litellm", "--all-containers", "--tail=200")))
	// Chat interface: Open WebUI never logs its keys or tool tokens (ADR 0008);
	// redacted anyway.
	write("open-webui.log", redactDiag(kc("-n", "jazo-chat", "logs", "deploy/open-webui", "--tail=300")))
	write("chat.txt", kc("-n", "jazo-chat", "get", "deploy,rs,pods,events", "-o", "wide"))
	// Audit journal: no Secret, and the collector never logs the token.
	write("audit.txt", kc("-n", "jazo-monitoring", "get", "helmreleases,statefulsets,deploy,pods,svc,pvc,networkpolicies", "-o", "wide")+
		"\n=== collector\n"+redactDiag(kc("-n", "jazo-monitoring", "logs", "deploy/jazo-audit-collector", "--tail=100"))+
		"\n=== loki\n"+kc("-n", "jazo-monitoring", "logs", "statefulset/jazo-audit-loki", "--tail=100"))
	t.Logf("diagnostics written to %s", dir)
}

// hostInfo returns the disk, memory, load and Docker usage of the machine
// running the test (the CI runner), best effort.
func hostInfo() string {
	var b strings.Builder
	for _, c := range [][]string{{"df", "-h", "/"}, {"free", "-m"}, {"uptime"}, {"docker", "stats", "--no-stream"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := exec.CommandContext(ctx, c[0], c[1:]...).CombinedOutput()
		cancel()
		fmt.Fprintf(&b, "=== %s\n%s", strings.Join(c, " "), out)
		if err != nil {
			fmt.Fprintf(&b, "(error: %v)\n", err)
		}
	}
	return b.String()
}

// apiKeyLineRE matches the api-key entry of a Secret's data, should one end up
// in a dump.
var apiKeyLineRE = regexp.MustCompile(`(?m)^(\s*api-key:).*$`)

func redactDiag(s string) string {
	return redact(apiKeyLineRE.ReplaceAllString(s, "$1 ***"))
}

func ready(s string) bool {
	a, b, ok := strings.Cut(s, "/")
	return ok && a == b
}

func promHasSeries(ctx context.Context, c *kube.Client, query string) (bool, error) {
	raw, err := c.Typed.CoreV1().Services("jazo-monitoring").
		ProxyGet("http", "kube-prometheus-stack-prometheus", "9090", "/api/v1/query", map[string]string{"query": query}).
		DoRaw(ctx)
	if err != nil {
		return false, err
	}
	var out struct {
		Status string `json:"status"`
		Data   struct {
			Result []json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, fmt.Errorf("decode %s: %w", raw, err)
	}
	if out.Status != "success" {
		return false, fmt.Errorf("prometheus query failed: %s", raw)
	}
	return len(out.Data.Result) > 0, nil
}

// promSample is one series of an instant query.
type promSample struct {
	labels map[string]string
	value  float64
}

func (s promSample) String() string { return fmt.Sprintf("%v %v", s.labels, s.value) }

// promQuery runs the instant query query against Prometheus (service proxy).
func promQuery(ctx context.Context, c *kube.Client, query string) ([]promSample, error) {
	raw, err := c.Typed.CoreV1().Services("jazo-monitoring").
		ProxyGet("http", "kube-prometheus-stack-prometheus", "9090", "/api/v1/query", map[string]string{"query": query}).
		DoRaw(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Status string `json:"status"`
		Data   struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Value  [2]any            `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode %s: %w", raw, err)
	}
	if out.Status != "success" {
		return nil, fmt.Errorf("prometheus query failed: %s", raw)
	}
	samples := make([]promSample, 0, len(out.Data.Result))
	for _, r := range out.Data.Result {
		v, _ := r.Value[1].(string)
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("value of %v: %w", r.Metric, err)
		}
		samples = append(samples, promSample{labels: r.Metric, value: f})
	}
	return samples, nil
}

func TestLocalInstall(t *testing.T) {
	root := repoRoot(t)
	bin := filepath.Join(root, "bin", "jazo")
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("missing %s (run `make build`): %v", bin, err)
	}
	var home string
	if keep() {
		// t.TempDir would be removed at the end: keep the state with the cluster.
		home = os.Getenv("E2E_HOME")
		if home == "" {
			var err error
			if home, err = os.MkdirTemp(os.TempDir(), "jazo-e2e-home-"); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("E2E_KEEP=1: JAZO_HOME=%s is kept", home)
	} else {
		home = t.TempDir()
		cleanup(t) // a stale cluster from an aborted run would hold the ports
	}
	t.Setenv("JAZO_HOME", home)
	kubeconfig := filepath.Join(home, "clusters", clusterName, "kubeconfig")

	t.Cleanup(func() {
		if t.Failed() {
			dumpDiagnostics(t, root, kubeconfig)
		}
		if keep() {
			t.Log("E2E_KEEP=1: leaving cluster in place")
			return
		}
		cleanup(t)
	})

	install := func(deadline time.Duration) time.Duration {
		start := time.Now()
		err := run(t, deadline, root, bin, "install", "--config", configPath(), "--platform-core-dir", "./platform-core")
		d := time.Since(start)
		if err != nil {
			t.Fatalf("jazo install failed after %s: %v", d, err)
		}
		return d
	}

	t.Logf("config: %s", configPath())
	// (a) criterion C1: the first model call comes under 15 minutes after the
	// start of the first install (or JAZO_E2E_FIRST_MAX on slow hosts). It is
	// tried while `jazo install` runs, which then waits for the chat
	// interface: that wait is bounded apart, by chatWaitMax.
	firstMax := firstInstallMax(t)
	cfgFile := configPath()
	if !filepath.IsAbs(cfgFile) {
		cfgFile = filepath.Join(root, cfgFile)
	}
	cfg, err := config.Load(cfgFile)
	if err != nil {
		t.Fatalf("load %s: %v", cfgFile, err)
	}
	watchCtx, stopWatch := context.WithCancel(context.Background())
	defer stopWatch()
	called := watchFirstCall(watchCtx, time.Now(), firstCallInterval, firstModelCall(cfg.BaseURL("api"), state.Dir(clusterName)))
	first := install(firstMax + chatWaitMax + deadlineMargin)
	t.Logf("first install: %s", first.Round(time.Second))
	// The installer has checked the admin key: a call that still fails a
	// minute after it returned is a failure, reported here.
	grace := time.AfterFunc(time.Minute, stopWatch)
	res := <-called
	grace.Stop()
	switch {
	case res.err != nil:
		t.Errorf("first model call: none succeeded during the first install nor in the minute after it: %v", res.err)
	case res.after > firstMax:
		t.Errorf("first model call came %s after the start of the first install, limit %s (criterion C1)", res.after.Round(time.Second), firstMax)
	default:
		t.Logf("first model call: %s after the start of the first install (limit %s)", res.after.Round(time.Second), firstMax)
	}
	if first > firstMax+chatWaitMax {
		t.Errorf("first install took %s, limit %s (%s to the first model call, then %s for the chat interface)",
			first.Round(time.Second), firstMax+chatWaitMax, firstMax, chatWaitMax)
	}

	// (a) state with endpoints.
	st, err := state.Load(clusterName)
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	if len(st.Endpoints) == 0 || st.Endpoints["api"] == "" {
		t.Fatalf("state has no api endpoint: %+v", st.Endpoints)
	}

	// (a) the default tenant is Ready: the operator reconciled it (Keycloak
	// group, LiteLLM team). Checked here so that a tenant that never becomes
	// Ready fails (a) with a clear message rather than (d).
	if ok, last := poll(context.Background(), time.Minute, 5*time.Second, func() (bool, string) {
		out, err := runOut(context.Background(), time.Minute, root, bin, "tenant", "list", "--cluster", clusterName)
		if err != nil {
			return false, fmt.Sprintf("jazo tenant list: %v: %s", err, strings.TrimSpace(out))
		}
		ready, found := tableCell(out, "default", "PRÊT")
		return found && ready == "oui", strings.TrimSpace(out)
	}); !ok {
		t.Fatalf("the default tenant is not Ready (PRÊT = oui) 60 s after the first install; last `jazo tenant list`:\n%s", last)
	}
	key1, err := os.ReadFile(st.AdminKeyPath)
	if err != nil || len(bytes.TrimSpace(key1)) == 0 {
		t.Fatalf("admin key unreadable or empty (%s): %v", st.AdminKeyPath, err)
	}
	caPEM, err := os.ReadFile(st.CACertPath)
	if err != nil {
		t.Fatalf("read CA: %v", err)
	}
	hc, err := installer.HTTPClientWithCA(caPEM)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	lc := &litellm.Client{BaseURL: st.Endpoints["api"], Key: strings.TrimSpace(string(key1)), HTTP: hc}

	// (b) chat completion through the gateway.
	reply, err := lc.Chat(ctx, "chat-default", "Réponds par un seul mot : bonjour")
	if err != nil {
		t.Errorf("chat completion: %v", err)
	} else if strings.TrimSpace(reply) == "" {
		t.Errorf("chat completion returned an empty reply")
	} else {
		t.Logf("chat reply: %q", reply)
	}

	// (b) embeddings through the gateway (the RAG of the chat interface):
	// the shared embed-default model answers with a non-empty vector.
	if r, err := embed(ctx, hc, st.Endpoints["api"], strings.TrimSpace(string(key1)), "embed-default",
		"La plateforme JAZO sert des modèles de langage sur site."); err != nil {
		t.Errorf("embeddings: %v", err)
	} else if r.Status != http.StatusOK || r.Dim == 0 {
		t.Errorf("embeddings embed-default: want 200 and a non-empty vector, got %s", r)
	} else {
		t.Logf("embeddings embed-default: 200, dimension %d", r.Dim)
	}

	// (b) models exposed.
	models, err := lc.Models(ctx)
	if err != nil {
		t.Errorf("list models: %v", err)
	}
	for _, want := range []string{"qwen2.5-0.5b-instruct", "chat-default", "bge-m3", "embed-default"} {
		if !slices.Contains(models, want) {
			t.Errorf("model %q not exposed, got %v", want, models)
		}
	}

	// (b) serving defaults of the catalogue: the proxy holds the default
	// answer length of the chat entry (defaultMaxTokens: 1024) on the model
	// and on its alias, in the form the operator reads back (a model it
	// could not read would be replaced at every reconciliation); the
	// embedding entry has none.
	registered, err := lc.ListModels(ctx)
	if err != nil {
		t.Errorf("list registered models: %v", err)
	}
	wantTokens := map[string]int{"qwen2.5-0.5b-instruct": 1024, "chat-default": 1024, "bge-m3": 0, "embed-default": 0}
	seen := map[string]bool{}
	for _, m := range registered {
		want, ok := wantTokens[m.Name]
		if !ok {
			continue
		}
		seen[m.Name] = true
		if m.MaxTokens != want || m.ReasoningEffort != "" {
			t.Errorf("registered model %s: max_tokens %d, reasoning_effort %q; want %d and none", m.Name, m.MaxTokens, m.ReasoningEffort, want)
		}
	}
	if len(seen) != len(wantTokens) {
		t.Errorf("registered models %v, want %v", seen, wantTokens)
	}

	// (b) Prometheus scrapes llama.cpp and LiteLLM (poll up to 2 min).
	kc, err := kube.NewClient(st.Kubeconfig)
	if err != nil {
		t.Fatalf("kube client: %v", err)
	}
	// The llama.cpp ServiceMonitor is rendered by the operator for the
	// ModelDeployment qwen2-5-0-5b: the job label is its Service name.
	for _, job := range []string{"qwen2-5-0-5b", "litellm"} {
		query := fmt.Sprintf(`up{job=~".*%s.*"} == 1`, job)
		deadline := time.Now().Add(2 * time.Minute)
		for {
			ok, qerr := promHasSeries(ctx, kc, query)
			if ok {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("prometheus: no series for %s after 2m (last error: %v)", query, qerr)
				break
			}
			time.Sleep(10 * time.Second)
		}
	}

	// (c) idempotent second install: same master key, same admin key, and
	// the first run's key still works afterwards.
	masterBefore, err := kc.ReadSecretKey(ctx, "jazo-gateway", "litellm-secrets", "LITELLM_MASTER_KEY")
	if err != nil {
		t.Fatalf("read master key: %v", err)
	}
	second := install(secondDeadline)
	t.Logf("second install: %s", second.Round(time.Second))
	if second > secondMax {
		t.Errorf("second install took %s, limit %s", second, secondMax)
	}
	key2, err := os.ReadFile(st.AdminKeyPath)
	if err != nil || !bytes.Equal(key1, key2) {
		t.Errorf("admin key changed after second install (read error: %v)", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel2()
	masterAfter, err := kc.ReadSecretKey(ctx2, "jazo-gateway", "litellm-secrets", "LITELLM_MASTER_KEY")
	if err != nil {
		t.Errorf("read master key after second install: %v", err)
	} else if !bytes.Equal(masterBefore, masterAfter) {
		t.Errorf("LITELLM_MASTER_KEY changed after second install")
	}
	if models, err := lc.Models(ctx2); err != nil {
		t.Errorf("first key rejected after second install (models): %v", err)
	} else if !slices.Contains(models, "chat-default") {
		t.Errorf("chat-default not exposed after second install, got %v", models)
	}
	if reply, err := lc.Chat(ctx2, "chat-default", "Réponds par un seul mot : bonjour"); err != nil {
		t.Errorf("first key rejected after second install (chat): %v", err)
	} else {
		t.Logf("chat reply after second install: %q", reply)
	}

	// (c2) to (f): chat interface, second tenant, upgrade, tenant deletion.
	if st.Endpoints["chat"] == "" || st.Endpoints["auth"] == "" {
		t.Fatalf("state has no chat or auth endpoint: %+v", st.Endpoints)
	}
	productSteps(t, &productEnv{
		root: root, bin: bin, kubeconfig: st.Kubeconfig,
		apiURL: st.Endpoints["api"], adminKey: strings.TrimSpace(string(key1)),
		hc: hc, kc: kc, grafanaURL: strings.TrimRight(st.Endpoints["grafana"], "/"),
		chat: chatEnv{
			chatURL: strings.TrimRight(st.Endpoints["chat"], "/"),
			authURL: strings.TrimRight(st.Endpoints["auth"], "/"),
		},
	})
}
