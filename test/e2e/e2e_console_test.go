// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// The console as the browser meets it (J3c): its page and Content-Security-
// Policy, its public configuration, and Grafana framed by it (D37, D38).
// Used by apiDelivered (c3), apiScenario (c9) and afterUpgradeAPI. Then the
// demonstration journey of the console in Chromium (c10).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// getHeaders GETs u without any credential, without following a redirect,
// and returns the status, the headers and the body.
func getHeaders(ctx context.Context, hc *http.Client, u string) (int, http.Header, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, "", err
	}
	c := &http.Client{Transport: hc.Transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, resp.Header, string(b), err
}

// originOf is scheme://host[:port] of u.
func originOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Scheme + "://" + p.Host
}

// grafanaFrameHeaders lists what is wrong in the headers of a Grafana answer
// for the frame of the console (D38): exactly the Content-Security-Policy
// frame-ancestors <console origin> of the route grafana, and no
// X-Frame-Options (allow_embedding).
func grafanaFrameHeaders(h http.Header, console string) []string {
	var out []string
	if got, want := h.Values("Content-Security-Policy"), []string{"frame-ancestors " + console}; !slices.Equal(got, want) {
		out = append(out, fmt.Sprintf("Content-Security-Policy %q, want %q", got, want))
	}
	if x := h.Values("X-Frame-Options"); len(x) > 0 {
		out = append(out, fmt.Sprintf("X-Frame-Options %q, want none (allow_embedding)", x))
	}
	return out
}

// consoleFrontDoor (J3c) checks, without a browser, what the browser of the
// console meets: the page / of the console (200, its Content-Security-Policy:
// nothing by default, the API of Keycloak, frames of Grafana, never framed
// itself), the public configuration (the public issuer and Grafana, with
// their port), and the headers of Grafana, on an answer of its API and on
// the redirect of a view to its login (framed by the console origin only,
// no X-Frame-Options). It returns the problems found, nil when none.
func consoleFrontDoor(ctx context.Context, e *productEnv) []string {
	base, err := consoleURL(e.apiURL)
	if err != nil {
		return []string{err.Error()}
	}
	var out []string
	st, h, body, err := getHeaders(ctx, e.hc, base+"/")
	if err != nil {
		return []string{fmt.Sprintf("GET %s/: %v", base, err)}
	}
	csp := h.Get("Content-Security-Policy")
	if st != http.StatusOK || !strings.HasPrefix(h.Get("Content-Type"), "text/html") || !strings.Contains(body, `lang="fr"`) {
		out = append(out, fmt.Sprintf("GET %s/: want 200 and the French HTML page, got %d %q", base, st, h.Get("Content-Type")))
	}
	directives := map[string]bool{}
	for _, d := range strings.Split(csp, ";") {
		directives[strings.TrimSpace(d)] = true
	}
	for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "connect-src 'self' " + originOf(e.chat.authURL),
		"frame-src " + originOf(e.grafanaURL) + " " + originOf(e.chat.authURL)} {
		if !directives[want] {
			out = append(out, fmt.Sprintf("GET %s/: Content-Security-Policy lacks %q: %q", base, want, csp))
		}
	}
	if strings.Contains(csp, "'unsafe-inline'") || strings.Contains(csp, "'unsafe-eval'") {
		out = append(out, fmt.Sprintf("GET %s/: Content-Security-Policy allows unsafe scripts: %q", base, csp))
	}

	st, _, body, err = getHeaders(ctx, e.hc, base+"/console-config.json")
	var cfg struct {
		Issuer     string `json:"issuer"`
		ClientID   string `json:"clientId"`
		GrafanaURL string `json:"grafanaUrl"`
	}
	switch {
	case err != nil:
		out = append(out, fmt.Sprintf("GET %s/console-config.json: %v", base, err))
	case st != http.StatusOK || json.Unmarshal([]byte(body), &cfg) != nil:
		out = append(out, fmt.Sprintf("GET %s/console-config.json: want 200 and JSON, got %d %s", base, st, truncate(body)))
	default:
		issuer, _ := url.Parse(cfg.Issuer)
		console, _ := url.Parse(base)
		if cfg.Issuer != e.chat.authURL+"/realms/jazo" || issuer == nil || console == nil || issuer.Port() != console.Port() {
			out = append(out, fmt.Sprintf("console-config.json: issuer %q, want the public issuer %s/realms/jazo with the port of the console", cfg.Issuer, e.chat.authURL))
		}
		if cfg.ClientID != consoleClientID || cfg.GrafanaURL != e.grafanaURL+"/" {
			out = append(out, fmt.Sprintf("console-config.json: clientId %q grafanaUrl %q, want %s and %s/", cfg.ClientID, cfg.GrafanaURL, consoleClientID, e.grafanaURL))
		}
	}

	for _, path := range []string{"/api/health", "/d/jazo-costs?kiosk"} {
		st, h, body, err := getHeaders(ctx, e.hc, e.grafanaURL+path)
		if err != nil {
			out = append(out, fmt.Sprintf("GET %s%s: %v", e.grafanaURL, path, err))
			continue
		}
		if path == "/api/health" && st != http.StatusOK {
			out = append(out, fmt.Sprintf("GET %s%s: want 200, got %d %s", e.grafanaURL, path, st, truncate(body)))
		}
		for _, p := range grafanaFrameHeaders(h, base) {
			out = append(out, fmt.Sprintf("GET %s%s (status %d): %s", e.grafanaURL, path, st, p))
		}
	}
	return out
}

// checkConsoleFrontDoor runs consoleFrontDoor until it passes, within wait
// (the routes and pods may still be settling), and reports the last problems.
func checkConsoleFrontDoor(t *testing.T, e *productEnv, step string, wait time.Duration) {
	t.Helper()
	ok, last := poll(e.ctx, wait, 5*time.Second, func() (bool, string) {
		p := consoleFrontDoor(e.ctx, e)
		return len(p) == 0, strings.Join(p, "; ")
	})
	if !ok {
		t.Errorf("(%s) console and Grafana as the browser meets them, within %s: %s", step, wait, last)
		return
	}
	t.Logf("(%s) console: GET / 200 with its CSP, console-config.json with the public issuer; Grafana: frame-ancestors of the console origin, no X-Frame-Options", step)
}

// framedView is where GET <grafana>/d/jazo-costs?kiosk, the address of the
// frame of the console, ends with the cookies of jar (a Keycloak session):
// the final answer, the hosts of the redirects, and whether Grafana opened
// a session.
type framedView struct {
	status   int
	final    *url.URL
	header   http.Header
	hosts    []string
	signedIn bool
}

func grafanaFramedView(ctx context.Context, e *productEnv, jar *cookiejar.Jar) (framedView, error) {
	var v framedView
	c := &http.Client{Transport: e.hc.Transport, Jar: jar, Timeout: 2 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			v.hosts = append(v.hosts, req.URL.Host)
			if len(via) >= 10 {
				return errors.New("more than 10 redirects")
			}
			return nil
		}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.grafanaURL+"/d/jazo-costs?kiosk", nil)
	if err != nil {
		return v, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return v, fmt.Errorf("GET /d/jazo-costs?kiosk: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	v.status, v.final, v.header = resp.StatusCode, resp.Request.URL, resp.Header
	grafana, _ := url.Parse(e.grafanaURL)
	for _, ck := range jar.Cookies(grafana) {
		if ck.Name == "grafana_session" && ck.Value != "" {
			v.signedIn = true
		}
	}
	return v, nil
}

// grafanaFrameProblem checks the frame of the console with the Keycloak
// session of s: for a platform administrator (admitted), the view after
// redirects through Keycloak only (auto_login, no form), 200 with the
// headers of the frame and a Grafana session; for anyone else, a refusal
// (back at /login, no session). It returns the problem ("" when none) and
// what happened.
func grafanaFrameProblem(e *productEnv, who string, s consoleSession, admitted bool) (problem, done string) {
	base, err := consoleURL(e.apiURL)
	if err != nil {
		return err.Error(), ""
	}
	v, err := grafanaFramedView(e.ctx, e, s.jar)
	if err != nil {
		return fmt.Sprintf("frame of the console as %s: %v", who, err), ""
	}
	grafana, _ := url.Parse(e.grafanaURL)
	auth, _ := url.Parse(e.chat.authURL)
	where := fmt.Sprintf("status %d at %s://%s%s after %v", v.status, v.final.Scheme, v.final.Host, v.final.Path, v.hosts)
	if !slices.Contains(v.hosts, auth.Host) {
		return fmt.Sprintf("frame of the console as %s: the redirects never went through Keycloak (auto_login): %s", who, where), ""
	}
	if !admitted {
		if v.signedIn || v.final.Host != grafana.Host || v.final.Path != "/login" {
			return fmt.Sprintf("GET %s/d/jazo-costs?kiosk with the Keycloak session of %s: want a refusal (back at /login, no Grafana session), got %s (session %v)", e.grafanaURL, who, where, v.signedIn), ""
		}
		return "", fmt.Sprintf("frame of the console as %s: refused by Grafana, back at /login after %v", who, v.hosts)
	}
	if v.status != http.StatusOK || v.final.Host != grafana.Host || v.final.Path != "/d/jazo-costs" || !v.final.Query().Has("kiosk") || !v.signedIn {
		return fmt.Sprintf("GET %s/d/jazo-costs?kiosk with the Keycloak session of %s: want 200 on the view with a Grafana session, got %s (session %v)", e.grafanaURL, who, where, v.signedIn), ""
	}
	if p := grafanaFrameHeaders(v.header, base); len(p) > 0 {
		return fmt.Sprintf("the view framed by the console, as %s: %s", who, strings.Join(p, "; ")), ""
	}
	return "", fmt.Sprintf("frame of the console as %s: 200 on /d/jazo-costs?kiosk after %v, Grafana session opened without a form", who, v.hosts)
}

// checkGrafanaFrame runs grafanaFrameProblem, within wait for a Grafana that
// may be restarting (0: once).
func checkGrafanaFrame(t *testing.T, e *productEnv, step, who string, s consoleSession, admitted bool, wait time.Duration) {
	t.Helper()
	var done string
	ok, last := poll(e.ctx, wait, 10*time.Second, func() (bool, string) {
		p, d := grafanaFrameProblem(e, who, s, admitted)
		done = d
		return p == "", p
	})
	if !ok {
		t.Errorf("(%s) %s", step, last)
		return
	}
	t.Logf("(%s) %s", step, done)
}

// The demonstration journey of the console in Chromium (c10, J3c Task 7):
// console/e2e-cluster/demo.spec.ts, run by Playwright with
// console/playwright.cluster.config.ts against this cluster.
const (
	// What the journey makes, then removes (demo.spec.ts): the tenant and
	// the instance dedicated to it, which goes with its namespace.
	demoTenant   = "equipe-demo"
	demoInstance = "qwen-demo"
	// Sign-ins, the tenant, a dedicated model started on the CPU (its
	// weights downloaded, 6 min for the dedicated instance of (d)), a key,
	// the journal and the frame of Grafana: the spec allows its two tests
	// 20 and 5 min; 3 min more for npx, Chromium and the origins.
	consoleJourneyMax = 28 * time.Minute
	// A deleted tenant and its namespace disappear within seconds (f: 3 s);
	// the pods of the instance stop with the namespace.
	demoGoneWait = 4 * time.Minute
)

// errConsoleJourneyDeadline is the cause of the end of the journey at
// consoleJourneyMax, told apart from the end of the budget of the steps.
var errConsoleJourneyDeadline = errors.New("console journey deadline")

// consoleJourneyArgs is the command line of the journey, run in console/ by
// the npx of .tools/node: nothing secret, the credentials go through the
// environment only.
var consoleJourneyArgs = []string{"--no-install", "playwright", "test", "-c", "playwright.cluster.config.ts"}

// journeyUser is a Keycloak user of the journey.
type journeyUser struct{ name, password string }

// consoleJourneyEnv is the environment of the journey: base (the one of go
// test), the Node.js and the Chromium of .tools (make console-browsers, no
// download), no telemetry, no snapshot of the page in error-context.md, no
// colour, and the variables read by console/e2e-cluster/fixtures.ts. Later
// entries win (os/exec keeps the last value of a duplicated key).
func consoleJourneyEnv(base []string, root, console string, admin, tenantAdmin journeyUser) []string {
	path := filepath.Join(root, ".tools", "node", "bin")
	for _, kv := range base {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok && v != "" {
			path += string(os.PathListSeparator) + v
		}
	}
	return append(slices.Clone(base),
		"PATH="+path,
		"PLAYWRIGHT_BROWSERS_PATH="+filepath.Join(root, ".tools", "ms-playwright"),
		"NEXT_TELEMETRY_DISABLED=1",
		"PLAYWRIGHT_NO_COPY_PROMPT=1",
		"FORCE_COLOR=0",
		"CONSOLE_URL="+console,
		"E2E_ADMIN_USER="+admin.name,
		"E2E_ADMIN_PASSWORD="+admin.password,
		"E2E_TENANT_ADMIN_USER="+tenantAdmin.name,
		"E2E_TENANT_ADMIN_PASSWORD="+tenantAdmin.password,
	)
}

// runConsoleJourney runs the journey and returns its combined output, not
// redacted (the caller logs it through logOutput). The whole process group
// (npx, the runner, Chromium) is killed at the deadline. The results folder
// is removed before (a run killed with go test may have left one) and
// after: the error-context.md of a failure repeats the errors, already in
// the output, and may hold an ARIA snapshot of a page.
func runConsoleJourney(ctx context.Context, root string, env []string) (string, error) {
	parent := ctx
	ctx, cancel := context.WithTimeoutCause(ctx, consoleJourneyMax, errConsoleJourneyDeadline)
	defer cancel()
	dir := filepath.Join(root, "console")
	results := filepath.Join(dir, "test-results-cluster")
	if err := os.RemoveAll(results); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(root, ".tools", "node", "bin", "npx"), consoleJourneyArgs...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	if rerr := os.RemoveAll(results); rerr != nil && err == nil {
		err = rerr
	}
	switch {
	case parent.Err() != nil:
		return buf.String(), fmt.Errorf("playwright: budget des étapes produit épuisé (%v): %w", context.Cause(parent), err)
	case errors.Is(context.Cause(ctx), errConsoleJourneyDeadline):
		return buf.String(), fmt.Errorf("playwright: délai du parcours de %s dépassé: %w", consoleJourneyMax, err)
	}
	return buf.String(), err
}

// journeyUserFor creates a Keycloak user of group for the journey, deleted
// when t ends.
func journeyUserFor(t *testing.T, e *productEnv, kcUser, prefix, group string) journeyUser {
	t.Helper()
	name, password, cleanup, err := newRealmUser(e.ctx, e, kcUser, prefix, group)
	if cleanup != nil {
		t.Cleanup(func() {
			if err := cleanup(); err != nil {
				t.Error(err)
			}
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	return journeyUser{name, password}
}

// demoLeft returns what is left of the journey: the Tenant equipe-demo, its
// namespace and any pod in it (the dedicated instance), read by kubectl get
// --ignore-not-found (an empty answer is an absent object).
func demoLeft(ctx context.Context, e *productEnv) ([]string, error) {
	var left []string
	for _, q := range [][]string{
		{"get", "tenant", demoTenant},
		{"get", "namespace", "tenant-" + demoTenant},
		{"-n", "tenant-" + demoTenant, "get", "pods"},
	} {
		out, err := kubectl(ctx, e.kubeconfig, append(q, "--ignore-not-found", "-o", "name")...)
		if err != nil {
			return nil, fmt.Errorf("kubectl %s: %v: %s", strings.Join(q, " "), err, truncate(out))
		}
		if out != "" {
			left = append(left, strings.Fields(out)...)
		}
	}
	return left, nil
}

// demoCleanup deletes equipe-demo when the journey left it (the journey
// deletes it itself, its dedicated instance with it; a journey stopped on
// the way does not), then waits until the tenant, its namespace and the
// pods of the instance are gone: the memory of the node is given back
// before (d) deploys its own instance. It runs even when the steps' context
// is over.
func demoCleanup(t *testing.T, e *productEnv) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.ctx), 2*demoGoneWait)
	defer cancel()
	if out, err := kubectl(ctx, e.kubeconfig, "get", "tenant", demoTenant, "--ignore-not-found", "-o", "jsonpath={.metadata.deletionTimestamp}/{.metadata.name}"); err == nil && strings.HasPrefix(out, "/") {
		t.Logf("cleanup: the tenant %s is still there (the journey did not delete it): deleted by the CLI", demoTenant)
		args := []string{"tenant", "delete", demoTenant, "--yes", "--cluster", clusterName}
		out, err := runOut(ctx, demoGoneWait, e.root, e.bin, args...)
		logOutput(t, "cleanup: jazo tenant delete: ", out)
		if err != nil {
			t.Logf("cleanup: jazo %s: %v", strings.Join(args, " "), err)
		}
	}
	ok, last := poll(ctx, demoGoneWait, 5*time.Second, func() (bool, string) {
		left, err := demoLeft(ctx, e)
		if err != nil {
			return false, err.Error()
		}
		return len(left) == 0, fmt.Sprint(left)
	})
	if !ok {
		t.Errorf("after the journey of the console: want %s, its namespace and the pods of %s gone within %s; left: %s", demoTenant, demoInstance, demoGoneWait, last)
		return
	}
	t.Logf("after the journey of the console: %s, its namespace and the pods of %s are gone", demoTenant, demoInstance)
}

// consoleBrowser (c10) runs the demonstration journey of the console in
// Chromium (console/e2e-cluster/demo.spec.ts): a platform administrator signs
// in through the page of Keycloak, creates equipe-demo, deploys qwen-demo
// dedicated to it and waits for it to run, makes a key whose value gets a
// completion of that instance (equipe-demo/qwen2.5-0.5b-instruct) from the
// gateway, finds the call in the journal, sees a panel of
// the view « Coûts (FinOps) » in the frame of Grafana, removes what she made
// and signs out; then an administrator of equipe-e2e (left by (c9)) sees her
// tenant only, no views and no end user. No request of the browser leaves
// the console, Keycloak and Grafana, and no Content-Security-Policy refuses
// anything. Both users are made for this step (those of (c9) are gone with
// it); their passwords reach Playwright through its environment only and
// are redacted from its output. equipe-demo is deleted even when the journey
// stops on the way, then it, its namespace and its pods are checked gone.
func consoleBrowser(t *testing.T, e *productEnv) {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	if ce.kcPassword == "" {
		t.Skip("(c2) did not read the Keycloak password")
	}
	if !e.scenario.ready {
		t.Skip("(c9) did not make " + scenarioTenant + " Ready")
	}
	console, err := consoleURL(e.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	if left, err := demoLeft(ctx, e); err != nil || len(left) > 0 {
		t.Fatalf("before the journey of the console: want no %s, namespace or pod of it; got %v, %v", demoTenant, left, err)
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Fatal(err)
	}
	admin := journeyUserFor(t, e, kcUser, "e2e-web-adm-", "platform-admins")
	tenantAdmin := journeyUserFor(t, e, kcUser, "e2e-web-tadm-", tenantAdminGroup(scenarioTenant))
	defer demoCleanup(t, e)

	start := time.Now()
	out, err := runConsoleJourney(ctx, e.root, consoleJourneyEnv(os.Environ(), e.root, console, admin, tenantAdmin))
	logOutput(t, "playwright: ", out, admin.password, tenantAdmin.password)
	if err != nil {
		t.Errorf("journey of the console in Chromium (console/e2e-cluster/demo.spec.ts) failed after %s: %s",
			time.Since(start).Round(time.Second), redact(err.Error(), admin.password, tenantAdmin.password))
		return
	}
	t.Logf("journey of the console in Chromium: passed in %s", time.Since(start).Round(time.Second))
}
