// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// Grafana views and default alerts (J3a, components/monitoring/dashboards
// and configs/rules-alerts.yaml): the six views are loaded under their uid
// in the folder JAZO, Prometheus accepts every query of their panels, the
// panels of expect-data-local.txt return data through Grafana (both
// datasources, Loki through its NetworkPolicy) after the calls of the
// previous steps, the six alerts are loaded and inactive, and only a member
// of platform-admins opens a Grafana session.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	dashboardsDir = "platform-core/components/monitoring/dashboards"
	grafanaFolder = "JAZO"
	// The sidecar loads a ConfigMap within seconds; Grafana provisions it
	// within its 30 s update interval.
	dashboardWait = 3 * time.Minute
	// A panel whose series appear with the next scrape or rule evaluation.
	panelDataWait = 3 * time.Minute
	// The config reloader of Prometheus picks a PrometheusRule up within a
	// minute or two.
	alertsWait = 3 * time.Minute
	// dataWindow is the time range of the data checks: the whole e2e run.
	dataWindow = "now-6h"
)

// emailRe finds an e-mail address in a label value.
var emailRe = regexp.MustCompile(`[^@\s"]+@[^@\s"]+\.[A-Za-z]{2,}`)

// personalDataLabels are the LiteLLM labels dropped at the source
// (prometheus_exclude_labels of components/litellm/config.yaml).
var personalDataLabels = []string{"end_user", "user", "user_email", "user_alias", "client_ip", "user_agent"}

// jazoAlerts are the default alerts of rules-alerts.yaml.
var jazoAlerts = []string{"JazoGPUSaturated", "JazoModelFailed", "JazoTenantQuotaNearLimit", "JazoCertificateExpiringSoon", "JazoAuditExportFailing", "JazoSpendLogPurgeFailed"}

// viewVars are the values given to the variables of the views for the
// checks: every model, tenant and status. viewMacros are those Grafana
// gives to its own macros, for the queries sent straight to Prometheus.
var (
	viewVars   = []string{"$modele", ".+", "$locataire", ".+", "$statut", ".+"}
	viewMacros = []string{"$__rate_interval", "2m", "$__interval", "1m", "$__range", "1h", "$__auto", "1m"}
	// leftVarRe finds a variable left unsubstituted (not a $1 of label_replace).
	leftVarRe = regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*`)
)

// view is a dashboard file, with the fields the checks read.
type view struct {
	file   string
	UID    string      `json:"uid"`
	Title  string      `json:"title"`
	Panels []viewPanel `json:"panels"`
}

type viewPanel struct {
	ID       int              `json:"id"`
	Type     string           `json:"type"`
	Title    string           `json:"title"`
	Interval string           `json:"interval"`
	Targets  []map[string]any `json:"targets"`
	Panels   []viewPanel      `json:"panels"`
}

func (p viewPanel) all() []viewPanel {
	out := []viewPanel{p}
	for _, c := range p.Panels {
		out = append(out, c.all()...)
	}
	return out
}

// dsUID returns the datasource uid of a target.
func dsUID(target map[string]any) string {
	ds, _ := target["datasource"].(map[string]any)
	uid, _ := ds["uid"].(string)
	return uid
}

// loadViews reads the six views and the panel titles of expect-data-local.txt.
func loadViews(t *testing.T, root string) ([]view, []string) {
	t.Helper()
	dir := filepath.Join(root, dashboardsDir)
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) != 6 {
		t.Fatalf("views of %s: %v (%d files, want 6)", dir, err, len(files))
	}
	var views []view
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var v view
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		v.file = filepath.Base(f)
		views = append(views, v)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "expect-data-local.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var expect []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			expect = append(expect, l)
		}
	}
	return views, expect
}

// substitute replaces the variables of the views (and the macros when
// macros is true) in expr; it fails on a variable it does not know.
func substitute(t *testing.T, where, expr string, macros bool) string {
	t.Helper()
	pairs := viewVars
	if macros {
		pairs = append(slices.Clone(viewMacros), viewVars...)
	}
	out := strings.NewReplacer(pairs...).Replace(expr)
	for _, v := range leftVarRe.FindAllString(out, -1) {
		if macros || !strings.HasPrefix(v, "$__") {
			t.Errorf("%s: variable %s has no test value (viewVars, viewMacros): %s", where, v, expr)
		}
	}
	return out
}

// grafanaClient calls the Grafana API through the gateway as the Grafana
// administrator (Secret grafana-admin, basic authentication), or, when jar
// is set, with the SSO session held by jar (no basic authentication).
type grafanaClient struct {
	base, user, password string
	hc                   *http.Client
	jar                  *cookiejar.Jar
}

func (g grafanaClient) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, g.base+path, r)
	if err != nil {
		return 0, nil, err
	}
	hc := g.hc
	if g.jar != nil {
		hc = &http.Client{Transport: g.hc.Transport, Jar: g.jar, Timeout: time.Minute}
	} else {
		req.SetBasicAuth(g.user, g.password)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, errors.New(redact(err.Error(), g.password))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, []byte(redact(string(raw), g.password)), err
}

// (g2) the Grafana views, the default alerts and the access to Grafana.
func grafanaDashboards(t *testing.T, e *productEnv) {
	if e.grafanaURL == "" {
		t.Fatal("no grafana endpoint in the state")
	}
	views, expect := loadViews(t, e.root)
	user, err := readSecret(e.ctx, e, auditNS, "grafana-admin", "admin-user")
	if err != nil {
		t.Fatal(err)
	}
	password, err := readSecret(e.ctx, e, auditNS, "grafana-admin", "admin-password")
	if err != nil {
		t.Fatal(err)
	}
	gc := grafanaClient{base: e.grafanaURL, user: user, password: password, hc: e.hc}

	dashboardsLoaded(t, e, gc, views)
	promQueriesAccepted(t, e, views)
	panelsHaveData(t, e, gc, views, expect)
	alertsLoaded(t, e)
	grafanaAccess(t, e, gc, views)
	lokiProxyReadOnly(t, e, gc)
	noPersonalDataInPrometheus(t, e)
	grafanaSessionsOpen(t, e)
}

// (g2-a) the six views exist in Grafana under their uid, in the folder JAZO.
func dashboardsLoaded(t *testing.T, e *productEnv, gc grafanaClient, views []view) {
	t.Helper()
	for _, v := range views {
		ok, last := poll(e.ctx, dashboardWait, 5*time.Second, func() (bool, string) {
			st, raw, err := gc.do(e.ctx, http.MethodGet, "/api/dashboards/uid/"+url.PathEscape(v.UID), nil)
			if err != nil {
				return false, err.Error()
			}
			var out struct {
				Dashboard struct {
					UID   string `json:"uid"`
					Title string `json:"title"`
				} `json:"dashboard"`
				Meta struct {
					FolderTitle string `json:"folderTitle"`
					Provisioned bool   `json:"provisioned"`
				} `json:"meta"`
			}
			if st != http.StatusOK || json.Unmarshal(raw, &out) != nil {
				return false, fmt.Sprintf("status %d: %s", st, truncate(string(raw)))
			}
			return out.Dashboard.Title == v.Title && out.Meta.FolderTitle == grafanaFolder && out.Meta.Provisioned,
				fmt.Sprintf("title %q, folder %q, provisioned %t", out.Dashboard.Title, out.Meta.FolderTitle, out.Meta.Provisioned)
		})
		if !ok {
			t.Errorf("(g2-a) view %s (%s): want %q in the folder %s, provisioned, within %s; last: %s",
				v.UID, v.file, v.Title, grafanaFolder, dashboardWait, last)
			continue
		}
		t.Logf("(g2-a) view %s: %s", v.UID, last)
	}
}

// (g2-b) Prometheus accepts every query of every panel (instant query, the
// macros of Grafana replaced by fixed durations).
func promQueriesAccepted(t *testing.T, e *productEnv, views []view) {
	t.Helper()
	n := 0
	for _, v := range views {
		for _, top := range v.Panels {
			for _, p := range top.all() {
				for _, tg := range p.Targets {
					if dsUID(tg) != "prometheus" {
						continue
					}
					expr, _ := tg["expr"].(string)
					where := fmt.Sprintf("%s « %s » %v", v.file, p.Title, tg["refId"])
					q := substitute(t, where, expr, true)
					if _, err := promQuery(e.ctx, e.kc, q); err != nil {
						t.Errorf("(g2-b) %s: Prometheus refuses the query: %v\n%s", where, err, q)
						continue
					}
					n++
				}
			}
		}
	}
	t.Logf("(g2-b) %d Prometheus queries of the views accepted", n)
}

// dsResult is the answer of /api/ds/query for one query.
type dsResult struct {
	Status int    `json:"status"`
	Error  string `json:"error"`
	Frames []struct {
		Schema struct {
			Fields []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"fields"`
		} `json:"schema"`
		Data struct {
			Values [][]any `json:"values"`
		} `json:"data"`
	} `json:"frames"`
}

// hasData reports a frame holding a number, or a log line.
func (r dsResult) hasData() bool {
	for _, f := range r.Frames {
		for i, field := range f.Schema.Fields {
			if i >= len(f.Data.Values) {
				break
			}
			for _, val := range f.Data.Values[i] {
				switch x := val.(type) {
				case float64:
					if field.Type == "number" && !math.IsNaN(x) && !math.IsInf(x, 0) {
						return true
					}
				case string:
					if field.Type == "string" && (field.Name == "Line" || field.Name == "body") && x != "" {
						return true
					}
				}
			}
		}
	}
	return false
}

// panelQuery runs the queries of p through Grafana (/api/ds/query) over
// dataWindow, as the panel does, and returns the result of each refId.
func panelQuery(t *testing.T, e *productEnv, gc grafanaClient, v view, p viewPanel) (map[string]dsResult, error) {
	t.Helper()
	intervalMs := 60000
	if d, err := time.ParseDuration(strings.Replace(p.Interval, "d", "h", 1)); err == nil && p.Interval != "" {
		if strings.HasSuffix(p.Interval, "d") {
			d *= 24
		}
		intervalMs = int(d.Milliseconds())
	}
	var queries []map[string]any
	for _, tg := range p.Targets {
		q := map[string]any{}
		for k, val := range tg {
			q[k] = val
		}
		expr, _ := tg["expr"].(string)
		q["expr"] = substitute(t, fmt.Sprintf("%s « %s »", v.file, p.Title), expr, false)
		q["intervalMs"] = intervalMs
		q["maxDataPoints"] = 500
		queries = append(queries, q)
	}
	st, raw, err := gc.do(e.ctx, http.MethodPost, "/api/ds/query", map[string]any{"from": dataWindow, "to": "now", "queries": queries})
	if err != nil {
		return nil, err
	}
	var out struct {
		Results map[string]dsResult `json:"results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("status %d: %s", st, truncate(string(raw)))
	}
	if st != http.StatusOK && len(out.Results) == 0 {
		return nil, fmt.Errorf("status %d: %s", st, truncate(string(raw)))
	}
	return out.Results, nil
}

// (g2-c) every panel of every view answers through Grafana without error,
// and the panels of expect-data-local.txt return data.
func panelsHaveData(t *testing.T, e *productEnv, gc grafanaClient, views []view, expect []string) {
	t.Helper()
	type ref struct {
		v view
		p viewPanel
	}
	var panels []ref
	for _, v := range views {
		for _, top := range v.Panels {
			for _, p := range top.all() {
				if len(p.Targets) > 0 {
					panels = append(panels, ref{v, p})
				}
			}
		}
	}
	want := map[string]bool{}
	for _, title := range expect {
		want[title] = true
	}
	pending := map[string]string{}
	for _, r := range panels {
		if want[r.p.Title] {
			pending[r.p.Title] = "not queried"
		}
	}
	for title := range want {
		if _, ok := pending[title]; !ok {
			t.Errorf("(g2-c) expect-data-local.txt names %q, a panel with no query in the views", title)
		}
	}
	errored := map[string]bool{}
	deadline := time.Now().Add(panelDataWait)
	for {
		for _, r := range panels {
			key := r.v.file + " « " + r.p.Title + " »"
			if _, waiting := pending[r.p.Title]; !waiting && errored[key] {
				continue
			}
			res, err := panelQuery(t, e, gc, r.v, r.p)
			if err != nil {
				pending[r.p.Title] = err.Error()
				continue
			}
			data := false
			for refID, rr := range res {
				if rr.Error != "" {
					if !errored[key] {
						t.Errorf("(g2-c) %s %s: Grafana answers an error: %s", key, refID, rr.Error)
					}
					errored[key] = true
				}
				data = data || rr.hasData()
			}
			if _, waiting := pending[r.p.Title]; waiting {
				if data {
					delete(pending, r.p.Title)
					t.Logf("(g2-c) %s: data", key)
				} else {
					pending[r.p.Title] = "no data"
				}
			}
		}
		if len(pending) == 0 || time.Now().After(deadline) || e.ctx.Err() != nil {
			break
		}
		time.Sleep(15 * time.Second)
	}
	var missing []string
	for title, why := range pending {
		missing = append(missing, fmt.Sprintf("%q (%s)", title, why))
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("(g2-c) panels of expect-data-local.txt without data after %s: %s", panelDataWait, strings.Join(missing, ", "))
	} else {
		t.Logf("(g2-c) the %d panels of expect-data-local.txt return data", len(want))
	}
}

// (g2-d) the six default alerts are loaded by Prometheus and inactive.
func alertsLoaded(t *testing.T, e *productEnv) {
	t.Helper()
	ok, last := poll(e.ctx, alertsWait, 10*time.Second, func() (bool, string) {
		raw, err := e.kc.Typed.CoreV1().Services(auditNS).
			ProxyGet("http", "kube-prometheus-stack-prometheus", "9090", "/api/v1/rules", map[string]string{"type": "alert"}).
			DoRaw(e.ctx)
		if err != nil {
			return false, err.Error()
		}
		var out struct {
			Data struct {
				Groups []struct {
					Name  string `json:"name"`
					Rules []struct {
						Name  string `json:"name"`
						State string `json:"state"`
					} `json:"rules"`
				} `json:"groups"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return false, err.Error()
		}
		states := map[string]string{}
		for _, g := range out.Data.Groups {
			for _, r := range g.Rules {
				if slices.Contains(jazoAlerts, r.Name) {
					states[r.Name] = g.Name + "/" + r.State
				}
			}
		}
		all := true
		for _, a := range jazoAlerts {
			all = all && states[a] == "jazo-alerts/inactive"
		}
		return all, fmt.Sprint(states)
	})
	if !ok {
		t.Errorf("(g2-d) default alerts: want %v loaded in the group jazo-alerts and inactive within %s; last: %s", jazoAlerts, alertsWait, last)
		return
	}
	t.Logf("(g2-d) default alerts loaded: %s", last)
}

// (g2-e) Grafana is reserved to platform-admins: a realm user outside the
// group is refused a session (and no Grafana user is created for it), admin
// (platform-admins) gets the role Viewer: it reads the audit view but cannot
// create a datasource (an organisation Admin could point one at Loki and
// push or erase entries through its proxy) nor create or test a contact
// point (a webhook is sent from the Grafana pod, which reaches Loki).
func grafanaAccess(t *testing.T, e *productEnv, gc grafanaClient, views []view) {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	kcPassword := ce.kcPassword
	if kcPassword == "" {
		var err error
		if kcPassword, err = readSecret(ctx, e, "jazo-auth", "keycloak-admin", "password"); err != nil {
			t.Errorf("(g2-e) %v", err)
			return
		}
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Errorf("(g2-e) %v", err)
		return
	}

	// admin, member of platform-admins: a session with the role Viewer.
	if jar, err := grafanaSSOLogin(ctx, t, e, ssoUser, kcPassword); err != nil {
		t.Errorf("(g2-e) Grafana SSO login of %s: %s", ssoUser, redact(err.Error(), kcPassword))
	} else if role, err := grafanaOrgRole(ctx, e, jar); err != nil || role != "Viewer" {
		t.Errorf("(g2-e) Grafana session of %s: want the role Viewer, got %q (%v)", ssoUser, role, err)
	} else {
		t.Logf("(g2-e) Grafana SSO login of %s (platform-admins): session with the role %s", ssoUser, role)
		sso := grafanaClient{base: gc.base, hc: gc.hc, jar: jar}
		viewerReadsAudit(t, e, sso, views)
		viewerCannotAddDatasource(t, e, gc, sso)
		viewerCannotUseContactPoints(t, e, gc, sso)
	}

	// A realm user outside platform-admins (member of tenants/default).
	adm, err := keycloakAdminToken(ctx, e, kcUser, kcPassword)
	if err != nil {
		t.Errorf("(g2-e) %s", redact(err.Error(), kcPassword))
		return
	}
	suffix, secret := make([]byte, 4), make([]byte, 24)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	name := "e2e-grafana-" + hex.EncodeToString(suffix)
	email := name + "@jazo.local"
	password := hex.EncodeToString(secret) + "Aa1!"
	uid, err := createRealmUser(ctx, e, adm, name, email, password)
	if uid != "" {
		defer func() {
			tok, err := keycloakAdminToken(context.WithoutCancel(ctx), e, kcUser, kcPassword)
			if err == nil {
				var st int
				var raw []byte
				st, raw, err = keycloakAdmin(context.WithoutCancel(ctx), e, tok, http.MethodDelete, "/admin/realms/jazo/users/"+uid, nil)
				if err == nil && st/100 != 2 {
					err = fmt.Errorf("status %d: %s", st, truncate(string(raw)))
				}
			}
			if err != nil {
				t.Errorf("(g2-e) delete %s from Keycloak: %s", name, redact(err.Error(), kcPassword))
			}
		}()
	}
	if err != nil {
		t.Errorf("(g2-e) %s", redact(err.Error(), password))
		return
	}
	jar, err := grafanaSSOLogin(ctx, t, e, name, password)
	if err == nil {
		role, rerr := grafanaOrgRole(ctx, e, jar)
		t.Errorf("(g2-e) Grafana SSO login of %s (outside platform-admins): want a refusal, got a session with the role %q (%v)", name, role, rerr)
		return
	}
	var refused errGrafanaRefused
	if !errors.As(err, &refused) {
		t.Errorf("(g2-e) Grafana SSO login of %s: %s", name, redact(err.Error(), password))
		return
	}
	// No Grafana user was created for it.
	st, raw, lerr := gc.do(ctx, http.MethodGet, "/api/users/lookup?loginOrEmail="+url.QueryEscape(email), nil)
	if lerr != nil || st != http.StatusNotFound {
		t.Errorf("(g2-e) Grafana user %s after the refused login: want 404, got %d %v: %s", email, st, lerr, truncate(string(raw)))
		return
	}
	t.Logf("(g2-e) Grafana SSO login of %s (outside platform-admins) refused: %s; no Grafana user created", name, refused)
}

// viewerReadsAudit runs the Loki query of the panel « Journal d'audit » of
// the audit view with the SSO session sso: a Viewer keeps the views.
func viewerReadsAudit(t *testing.T, e *productEnv, sso grafanaClient, views []view) {
	t.Helper()
	for _, v := range views {
		for _, top := range v.Panels {
			for _, p := range top.all() {
				if p.Title != "Journal d'audit" || len(p.Targets) == 0 || dsUID(p.Targets[0]) != "jazo-loki" {
					continue
				}
				res, err := panelQuery(t, e, sso, v, p)
				if err != nil {
					t.Errorf("(g2-e) audit view query with the Viewer session: %v", err)
					return
				}
				for refID, rr := range res {
					if rr.Error != "" || !rr.hasData() {
						t.Errorf("(g2-e) audit view query %s with the Viewer session: want data, got error %q", refID, rr.Error)
						return
					}
				}
				if len(res) == 0 {
					t.Errorf("(g2-e) audit view query with the Viewer session: no result")
					return
				}
				t.Logf("(g2-e) the Viewer session reads the audit view « %s » (jazo-loki): data", p.Title)
				return
			}
		}
	}
	t.Errorf("(g2-e) no panel « Journal d'audit » on the datasource jazo-loki in the views")
}

// grafanaPermissionDenied reports a 403 whose body is Grafana's refusal for
// a missing permission (accesscontrol deny of Grafana 13.3.0: title « Access
// denied », message « … Permissions needed: … »), and not, for instance, a
// CSRF or origin refusal, which is also a 403.
func grafanaPermissionDenied(st int, raw []byte) bool {
	return st == http.StatusForbidden && bytes.Contains(raw, []byte("Access denied")) &&
		bytes.Contains(raw, []byte("Permissions needed"))
}

// viewerCannotAddDatasource checks that the SSO session sso (Viewer) cannot
// create a datasource of another type than Loki pointing at Loki, whose
// proxy would forward push and delete; the administrator client gc checks
// that none exists afterwards and deletes it otherwise.
func viewerCannotAddDatasource(t *testing.T, e *productEnv, gc, sso grafanaClient) {
	t.Helper()
	const uid = "e2e-viewer-forbidden"
	defer func() {
		st, raw, err := gc.do(context.WithoutCancel(e.ctx), http.MethodGet, "/api/datasources/uid/"+uid, nil)
		switch {
		case err != nil:
			t.Errorf("(g2-e) GET datasource %s as the Grafana administrator: %v", uid, err)
		case st == http.StatusOK:
			t.Errorf("(g2-e) a datasource %s exists after the Viewer's attempt: %s", uid, truncate(string(raw)))
			if st, raw, err := gc.do(context.WithoutCancel(e.ctx), http.MethodDelete, "/api/datasources/uid/"+uid, nil); err != nil || st != http.StatusOK {
				t.Errorf("(g2-e) delete datasource %s: %d %v: %s", uid, st, err, truncate(string(raw)))
			}
		case st != http.StatusNotFound:
			t.Errorf("(g2-e) GET datasource %s as the Grafana administrator: want 404, got %d: %s", uid, st, truncate(string(raw)))
		default:
			t.Logf("(g2-e) no datasource %s after the Viewer's attempt", uid)
		}
	}()
	ds := map[string]any{
		"name": uid, "uid": uid, "type": "graphite", "access": "proxy",
		"url": "http://jazo-audit-loki.jazo-monitoring.svc:3100",
	}
	st, raw, err := sso.do(e.ctx, http.MethodPost, "/api/datasources", ds)
	if err != nil || !grafanaPermissionDenied(st, raw) {
		t.Errorf("(g2-e) POST /api/datasources (graphite to Loki) with the Viewer session: want 403 for a missing permission, got %d %v: %s", st, err, truncate(string(raw)))
		return
	}
	t.Logf("(g2-e) POST /api/datasources (graphite to Loki) with the Viewer session: 403 (%s)", truncate(string(raw)))
}

// viewerCannotUseContactPoints checks that the SSO session sso (Viewer)
// can neither test nor create a contact point of the Grafana-managed
// Alertmanager: a webhook is sent from the Grafana pod, which the Loki
// NetworkPolicy admits. Routes and permissions read in
// pkg/services/ngalert/api/authorization.go of Grafana v13.3.0. The webhook
// URL is Loki's harmless /ready; the administrator client gc checks that no
// contact point was created and deletes it otherwise.
func viewerCannotUseContactPoints(t *testing.T, e *productEnv, gc, sso grafanaClient) {
	t.Helper()
	const name = "e2e-viewer-forbidden"
	webhook := map[string]any{"url": "http://jazo-audit-loki.jazo-monitoring.svc:3100/ready"}
	defer func() {
		ctx := context.WithoutCancel(e.ctx)
		st, raw, err := gc.do(ctx, http.MethodGet, "/api/v1/provisioning/contact-points?"+url.Values{"name": {name}}.Encode(), nil)
		var cps []struct {
			UID string `json:"uid"`
		}
		if err != nil || st != http.StatusOK || json.Unmarshal(raw, &cps) != nil {
			t.Errorf("(g2-e) GET contact points named %s as the Grafana administrator: %d %v: %s", name, st, err, truncate(string(raw)))
			return
		}
		for _, cp := range cps {
			t.Errorf("(g2-e) a contact point %s (uid %s) exists after the Viewer's attempt", name, cp.UID)
			if st, raw, err := gc.do(ctx, http.MethodDelete, "/api/v1/provisioning/contact-points/"+cp.UID, nil); err != nil || st/100 != 2 {
				t.Errorf("(g2-e) delete contact point %s: %d %v: %s", cp.UID, st, err, truncate(string(raw)))
			}
		}
		if len(cps) == 0 {
			t.Logf("(g2-e) no contact point %s after the Viewer's attempt", name)
		}
	}()
	for _, c := range []struct {
		path string
		body any
	}{
		{"/api/alertmanager/grafana/config/api/v1/receivers/test", map[string]any{
			"receivers": []any{map[string]any{"name": name, "grafana_managed_receiver_configs": []any{
				map[string]any{"name": name, "type": "webhook", "settings": webhook},
			}}},
		}},
		{"/api/v1/provisioning/contact-points", map[string]any{"name": name, "type": "webhook", "settings": webhook}},
	} {
		st, raw, err := sso.do(e.ctx, http.MethodPost, c.path, c.body)
		if err != nil || !grafanaPermissionDenied(st, raw) {
			t.Errorf("(g2-e) POST %s (webhook to Loki) with the Viewer session: want 403 for a missing permission, got %d %v: %s", c.path, st, err, truncate(string(raw)))
			continue
		}
		t.Logf("(g2-e) POST %s (webhook to Loki) with the Viewer session: 403", c.path)
	}
}

// errGrafanaRefused is a Keycloak login that Grafana did not turn into a session.
type errGrafanaRefused struct{ where string }

func (e errGrafanaRefused) Error() string { return "no Grafana session, back at " + e.where }

// grafanaSSOLogin logs user in like a browser: Grafana OAuth login,
// Keycloak login form, callback. It returns the cookie jar holding the
// Grafana session, or errGrafanaRefused when Keycloak accepted the password
// and Grafana opened no session. Errors never carry the password.
func grafanaSSOLogin(ctx context.Context, t testing.TB, e *productEnv, user, password string) (*cookiejar.Jar, error) {
	// The first GET only is retried on a gateway error (getLoginPage).
	c, jar, resp, page, err := getLoginPage(ctx, t, e.hc.Transport, e.grafanaURL+"/login/generic_oauth", "/login/generic_oauth", loginPageRetryWait)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Keycloak login page %s: status %d: %s", resp.Request.URL.Path, resp.StatusCode, pageText(page))
	}
	var action string
	for _, tag := range kcFormRE.FindAllString(string(page), -1) {
		if strings.Contains(tag, "kc-form-login") {
			if m := kcActionRE.FindStringSubmatch(tag); m != nil {
				action = html.UnescapeString(m[1])
			}
		}
	}
	if action == "" {
		return nil, fmt.Errorf("no Keycloak login form at %s://%s%s: %s", resp.Request.URL.Scheme, resp.Request.URL.Host, resp.Request.URL.Path, pageText(page))
	}
	form := url.Values{"username": {user}, "password": {password}, "credentialId": {""}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, action, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, errors.New("Keycloak login form action is not a URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST Keycloak login form: %s", redact(err.Error(), password))
	}
	page, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	final := resp.Request.URL
	grafana, _ := url.Parse(e.grafanaURL)
	if final.Host != grafana.Host {
		// Still on Keycloak: the password was refused or the form changed.
		return nil, fmt.Errorf("after the Keycloak form: status %d at %s://%s%s: %s", resp.StatusCode, final.Scheme, final.Host, final.Path, pageText(page))
	}
	for _, ck := range jar.Cookies(grafana) {
		if ck.Name == "grafana_session" && ck.Value != "" {
			return jar, nil
		}
	}
	return nil, errGrafanaRefused{where: fmt.Sprintf("%s (status %d)", final.Path, resp.StatusCode)}
}

// grafanaOrgRole returns the role of the session of jar in the main
// organisation of Grafana.
func grafanaOrgRole(ctx context.Context, e *productEnv, jar *cookiejar.Jar) (string, error) {
	c := &http.Client{Transport: e.hc.Transport, Jar: jar, Timeout: time.Minute}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.grafanaURL+"/api/user/orgs", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var orgs []struct {
		OrgID int    `json:"orgId"`
		Role  string `json:"role"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &orgs) != nil {
		return "", fmt.Errorf("GET /api/user/orgs: status %d: %s", resp.StatusCode, truncate(string(raw)))
	}
	for _, o := range orgs {
		if o.OrgID == 1 {
			return o.Role, nil
		}
	}
	return "", fmt.Errorf("no role in the main organisation: %s", truncate(string(raw)))
}

// promGet calls the Prometheus API (service proxy) and decodes data.
func promGet(ctx context.Context, e *productEnv, path string, params map[string]string, data any) error {
	raw, err := e.kc.Typed.CoreV1().Services(auditNS).
		ProxyGet("http", "kube-prometheus-stack-prometheus", "9090", path, params).DoRaw(ctx)
	if err != nil {
		return err
	}
	var out struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Status != "success" {
		return fmt.Errorf("%s: %v: %s", path, err, truncate(string(raw)))
	}
	return json.Unmarshal(out.Data, data)
}

// (g2-f) no personal data in Prometheus: after the calls of (c2) and (g),
// which carry end-user e-mails, no LiteLLM series has a label naming a
// person or a caller, and no label value of any series is an e-mail.
func noPersonalDataInPrometheus(t *testing.T, e *productEnv) {
	t.Helper()
	ctx := e.ctx
	var litellmLabels []string
	if err := promGet(ctx, e, "/api/v1/labels", map[string]string{"match[]": `{__name__=~"litellm_.+"}`}, &litellmLabels); err != nil {
		t.Errorf("(g2-f) labels of the LiteLLM series: %v", err)
		return
	}
	if len(litellmLabels) == 0 || !slices.Contains(litellmLabels, "team") {
		t.Errorf("(g2-f) labels of the LiteLLM series %v: want the series of the calls, with team", litellmLabels)
	}
	for _, l := range personalDataLabels {
		if slices.Contains(litellmLabels, l) {
			var values []string
			_ = promGet(ctx, e, "/api/v1/label/"+l+"/values", map[string]string{"match[]": `{__name__=~"litellm_.+"}`}, &values)
			t.Errorf("(g2-f) LiteLLM series carry the label %s (values %v): prometheus_exclude_labels is not applied", l, values)
		}
	}
	var names []string
	if err := promGet(ctx, e, "/api/v1/labels", nil, &names); err != nil {
		t.Errorf("(g2-f) label names: %v", err)
		return
	}
	found := 0
	for _, n := range names {
		var values []string
		if err := promGet(ctx, e, "/api/v1/label/"+url.PathEscape(n)+"/values", nil, &values); err != nil {
			t.Errorf("(g2-f) values of %s: %v", n, err)
			continue
		}
		for _, v := range values {
			if emailRe.MatchString(v) {
				found++
				t.Errorf("(g2-f) label %s has the value %q: an e-mail address in Prometheus", n, v)
			}
		}
	}
	if found == 0 {
		t.Logf("(g2-f) %d label names of Prometheus checked: no e-mail address; the LiteLLM series have none of %v", len(names), personalDataLabels)
	}
}

// (g2-g) the datasource jazo-loki is read-only through Grafana: its proxy
// refuses the write and erase endpoints of Loki (Grafana 13.3.0 allows only
// listed POSTs on a Loki datasource), so no Grafana user can forge or erase
// audit entries through jazo-loki around the collector and jazo audit erase.
// This holds for this datasource only: the refusal is per datasource type,
// and an organisation Admin could create another datasource pointing at
// Loki, an Editor a webhook contact point sent from the Grafana pod (read in
// Grafana's source, not exercised); hence platform-admins get Viewer, who
// can do neither (g2-e), and the Secret grafana-admin is held like a
// kubeconfig. The tenant label is fake and the timestamp far past: nothing
// is written even if the proxy forwarded.
func lokiProxyReadOnly(t *testing.T, e *productEnv, gc grafanaClient) {
	t.Helper()
	base := "/api/datasources/proxy/uid/jazo-loki/loki/api/v1/"
	push := map[string]any{"streams": []any{map[string]any{
		"stream": map[string]string{"service_name": "jazo-audit", "tenant": "e2e-proxy-fake", "status": "success"},
		"values": [][]string{{"1000000000", `{"id":"e2e-proxy-fake"}`}},
	}}}
	erase := "delete?" + url.Values{"query": {`{tenant="e2e-proxy-fake"}`}, "start": {"1"}, "end": {"2"}}.Encode()
	if st, raw, err := gc.do(e.ctx, http.MethodGet, base+"labels", nil); err != nil || st != http.StatusOK {
		t.Errorf("(g2-g) GET labels through the Grafana proxy: want 200, got %d %v: %s", st, err, truncate(string(raw)))
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, base + "push", push},
		{http.MethodPost, base + erase, nil},
		{http.MethodDelete, base + "delete?request_id=e2e-proxy-fake", nil},
	} {
		st, raw, err := gc.do(e.ctx, c.method, c.path, c.body)
		if err != nil || st != http.StatusForbidden {
			t.Errorf("(g2-g) %s %s through the Grafana proxy: want 403, got %d %v: %s", c.method, c.path, st, err, truncate(string(raw)))
			continue
		}
		t.Logf("(g2-g) %s %s through the Grafana proxy: 403", c.method, strings.SplitN(c.path, "?", 2)[0])
	}
}
