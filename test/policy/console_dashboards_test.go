// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The console frames the six Grafana views (D38): Grafana stays on its own
// host, allows embedding, and its route lets only the console origin frame
// it. Nothing else of the Grafana login is loosened.

// consoleViewsFile lists the views of the console screen « Vues Grafana »,
// read as a file (test/policy imports nothing from console/).
const consoleViewsFile = "src/features/dashboards/views.ts"

// consoleViewsArrayRE finds the array literal of the views.
var consoleViewsArrayRE = regexp.MustCompile(`(?s)export const views: View\[\] = \[(.*?)\n\];`)

// consoleViewRE finds an entry { uid: "...", title: "..." } of views.ts.
var consoleViewRE = regexp.MustCompile(`\{\s*uid:\s*"([^"]+)",\s*title:\s*"([^"]+)"\s*,?\s*\}`)

// grafanaFrameAncestors is the Content-Security-Policy of every Grafana
// page: framed by the console origin only (the Flux variable written by
// internal/secrets, the origin as a browser serialises it).
const grafanaFrameAncestors = "frame-ancestors " + consoleOrigin

// TestConsoleDashboards_uidsExist checks that each view of views.ts is a file
// of components/monitoring/dashboards (its uid and its title), and that each
// of the six files is a view of the console.
func TestConsoleDashboards_uidsExist(t *testing.T) {
	file := string(readConsoleFile(t, consoleViewsFile))
	m := consoleViewsArrayRE.FindStringSubmatch(file)
	if m == nil {
		t.Fatalf("%s: no array export const views: View[] = [ ... ];", consoleViewsFile)
	}
	src := m[1]
	inConsole := map[string]string{}
	var order []string
	for _, v := range consoleViewRE.FindAllStringSubmatch(src, -1) {
		if _, dup := inConsole[v[1]]; dup {
			t.Errorf("%s: view %s listed twice", consoleViewsFile, v[1])
		}
		inConsole[v[1]] = v[2]
		order = append(order, v[1])
	}
	if strings.Count(src, "uid:") != len(order) {
		t.Errorf("%s: %d uid: keys, %d read as { uid, title }: write each view on the form { uid: \"...\", title: \"...\" }", consoleViewsFile, strings.Count(src, "uid:"), len(order))
	}
	inGrafana := map[string]string{}
	for f := range dashboardTitles {
		d, _ := loadDashboard(t, f)
		inGrafana[d.UID] = d.Title
	}
	for uid, title := range inConsole {
		want, ok := inGrafana[uid]
		switch {
		case !ok:
			t.Errorf("%s: view %s is not the uid of a file of %s", consoleViewsFile, uid, dashboardsDir)
		case want != title:
			t.Errorf("%s: view %s has the title %q, the dashboard %q", consoleViewsFile, uid, title, want)
		}
	}
	var missing []string
	for uid := range inGrafana {
		if _, ok := inConsole[uid]; !ok {
			missing = append(missing, uid)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("%s lacks the views %v", consoleViewsFile, missing)
	}
	if len(order) != 6 {
		t.Errorf("%s: %d views %v, want the six of spec §5.7", consoleViewsFile, len(order), order)
	}
}

// TestGrafana_embeddingOnlyFromConsole checks the embedding of D38: Grafana
// allows it (no X-Frame-Options: deny), signs in through Keycloak without a
// click (auto_login), keeps its session cookie SameSite (lax by default, never
// none), emits no Content-Security-Policy of its own (the route sets the
// header, which would replace it), and every rule of its route sets
// frame-ancestors to the console origin only; the login stays reserved to
// platform-admins with the role Viewer, without anonymous access; Keycloak's
// own framing headers are left as they are.
func TestGrafana_embeddingOnlyFromConsole(t *testing.T) {
	ini := grafanaIni(t)
	if v, _ := ini("security", "allow_embedding"); v != true {
		t.Errorf("grafana.ini security.allow_embedding %v, want true (else Grafana answers X-Frame-Options: deny)", v)
	}
	if v, _ := ini("auth.generic_oauth", "auto_login"); v != true {
		t.Errorf("grafana.ini auth.generic_oauth.auto_login %v, want true (the frame signs in through Keycloak without a click)", v)
	}
	// The legacy switch applies to every provider; the provider's own key is the one used.
	if v, ok := ini("auth", "oauth_auto_login"); ok {
		t.Errorf("grafana.ini auth.oauth_auto_login = %v: use auth.generic_oauth.auto_login", v)
	}
	// Console and Grafana are two origins of the same site: the default
	// SameSite=Lax cookie is sent in the frame. none (or disabled) would send
	// it from any site.
	if v, ok := ini("security", "cookie_samesite"); ok && v != "lax" && v != "strict" {
		t.Errorf("grafana.ini security.cookie_samesite %v: keep lax (the default) or strict", v)
	}
	// The route sets (replaces) Content-Security-Policy: a policy of
	// Grafana's own would be dropped without a word.
	for _, k := range []string{"content_security_policy", "content_security_policy_report_only"} {
		if v, ok := ini("security", k); ok && v != false {
			t.Errorf("grafana.ini security.%s %v: the route sets the Content-Security-Policy of Grafana and would replace it; merge both first", k, v)
		}
	}
	for _, p := range grafanaLoginProblems(ini) {
		t.Error(p)
	}

	route := rendered(t, "platform-core/components/monitoring/configs/", "HTTPRoute", "grafana")
	if hosts := strs(route, "spec", "hostnames"); !slices.Equal(hosts, []string{"grafana.${JAZO_DOMAIN}"}) {
		t.Errorf("HTTPRoute grafana: hostnames %v, want [grafana.${JAZO_DOMAIN}] (an origin distinct from the console, D38)", hosts)
	}
	rules := list(route, "spec", "rules")
	if len(rules) == 0 {
		t.Fatal("HTTPRoute grafana: no rule")
	}
	for i, r := range rules {
		for _, p := range frameAncestorsProblems(list(r, "filters")) {
			t.Errorf("HTTPRoute grafana rule %d: %s", i, p)
		}
	}

	// Keycloak's framing headers are not touched: its pages stay framed by
	// itself only, and the sign-in in the frame goes through redirects.
	ri := rendered(t, "platform-core/components/", "KeycloakRealmImport", "jazo")
	if v, ok := lookup(ri, "spec", "realm", "browserSecurityHeaders"); ok {
		t.Errorf("realm jazo: browserSecurityHeaders %v: Keycloak's framing headers stay at their defaults", v)
	}
}

// frameAncestorsProblems checks the filters of a rule of the Grafana route:
// one ResponseHeaderModifier that sets Content-Security-Policy to
// grafanaFrameAncestors, and nothing that adds a second policy or an
// X-Frame-Options.
func frameAncestorsProblems(filters []map[string]any) []string {
	var out []string
	sets := 0
	for _, f := range filters {
		if str(f, "type") != "ResponseHeaderModifier" {
			continue
		}
		for _, op := range []string{"set", "add"} {
			for _, h := range list(f, "responseHeaderModifier", op) {
				name := strings.ToLower(str(h, "name"))
				switch {
				case name == "content-security-policy" && op == "set":
					sets++
					if v := str(h, "value"); v != grafanaFrameAncestors {
						out = append(out, fmt.Sprintf("Content-Security-Policy %q, want exactly %q", v, grafanaFrameAncestors))
					}
				case name == "content-security-policy" || name == "content-security-policy-report-only" || name == "x-frame-options":
					out = append(out, fmt.Sprintf("%s %s: only set Content-Security-Policy %q", op, str(h, "name"), grafanaFrameAncestors))
				}
			}
		}
	}
	if sets != 1 {
		out = append(out, fmt.Sprintf("%d ResponseHeaderModifier setting Content-Security-Policy, want 1 (%q)", sets, grafanaFrameAncestors))
	}
	return out
}

// TestGrafana_sessionFollowsKeycloak checks that the Grafana session ends
// with the Keycloak session (J3c, final review I2): use_refresh_token makes
// Grafana 13.3.0 refresh the token of a session once it has expired and
// revoke the session when Keycloak refuses (pkg/services/authn/authnimpl/
// sync/oauth_token_sync.go). The refresh token must stay the ordinary one,
// bound to the Keycloak session: an offline token would outlive the logout.
// So offline_access is neither requested (scopes) nor available to the
// client grafana: its lists of client scopes are declared (once one is,
// Keycloak 26.8.2 keeps only the scopes listed, RepresentationToModel
// updateClientScopes; with none, the client would keep what the realm gives
// it) and neither holds offline_access.
func TestGrafana_sessionFollowsKeycloak(t *testing.T) {
	ini := grafanaIni(t)
	if v, _ := ini("auth.generic_oauth", "use_refresh_token"); v != true {
		t.Errorf("grafana.ini auth.generic_oauth.use_refresh_token %v, want true (else the Grafana session outlives the Keycloak logout)", v)
	}
	scopes, _ := ini("auth.generic_oauth", "scopes")
	s, _ := scopes.(string)
	for _, sc := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' }) {
		if sc == "offline_access" {
			t.Errorf("grafana.ini auth.generic_oauth.scopes %q requests offline_access: an offline token outlives the Keycloak session", s)
		}
	}
	if !strings.Contains(" "+s+" ", " openid ") {
		t.Errorf("grafana.ini auth.generic_oauth.scopes %q: want openid (the identity token, whose expiry Grafana also checks)", s)
	}

	ri := rendered(t, "platform-core/components/", "KeycloakRealmImport", "jazo")
	var client map[string]any
	for _, c := range list(ri, "spec", "realm", "clients") {
		if str(c, "clientId") == "grafana" {
			client = c
		}
	}
	if client == nil {
		t.Fatal("realm jazo: no client grafana")
	}
	if len(strs(client, "defaultClientScopes")) == 0 {
		t.Errorf("realm jazo, client grafana: no defaultClientScopes; the import would keep the client scopes the realm gives, offline_access possibly")
	}
	for _, k := range []string{"defaultClientScopes", "optionalClientScopes"} {
		if slices.Contains(strs(client, k), "offline_access") {
			t.Errorf("realm jazo, client grafana: %s holds offline_access", k)
		}
	}
	if v := str(client, "attributes", "use.refresh.tokens"); v != "" && v != "true" {
		t.Errorf("realm jazo, client grafana: use.refresh.tokens %q, want the default (true): Grafana needs a refresh token", v)
	}
	if v, _ := lookup(client, "publicClient"); v != false {
		t.Errorf("realm jazo, client grafana: publicClient %v, want false (confidential client)", v)
	}
}
