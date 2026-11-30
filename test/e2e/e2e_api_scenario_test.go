// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// End-to-end scenario of jazo-api (J3b, c9): four real users of Keycloak, each
// with the token of the console, drive a tenant created through the API.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	scenarioTenant = "equipe-e2e"
	// Quotas given at creation, which the metrics route must give back.
	scenarioTokenQuota = 5000000
	scenarioGPUQuota   = "1"
	scenarioEndUser    = "scenario@example.org"
	apiRoleName        = "jazo-api-keys"
	// The alias of the key of an ApiKey in LiteLLM, and in the journal: <namespace>/<name>
	// (internal/operator/apikey.Alias).
	scenarioKeyAlias = "tenant-" + scenarioTenant + "/e2e-scn"
	// The operator recreates a deleted Role from its watch: seconds, 60 s at most.
	apiRoleWait = time.Minute
	// An audit entry reaches Loki within seconds (e2e (g) allows 90 s).
	scenarioAuditWait = 90 * time.Second
	scenarioReadyWait = 2 * time.Minute
)

// apiCaller sends requests to the console as one user.
type apiCaller struct {
	t     *testing.T
	e     *productEnv
	base  string
	token string
	who   string
}

func (c apiCaller) call(method, path, body string) (int, string) {
	c.t.Helper()
	st, out, err := apiSend(c.e.ctx, c.e.hc, method, c.base+path, c.token, body, time.Minute)
	if err != nil {
		c.t.Fatalf("%s %s as %s: %v", method, path, c.who, err)
	}
	return st, out
}

// try is call that reports a transport error instead of stopping the test:
// the waits use it, a reset connection is one more attempt.
func (c apiCaller) try(method, path, body string) (int, string, error) {
	return apiSend(c.e.ctx, c.e.hc, method, c.base+path, c.token, body, time.Minute)
}

// mask removes the key value from s, then every LiteLLM key shape, and only
// then shortens it (a value cut at the limit would escape the masking).
func mask(s string, secrets ...string) string {
	return truncate(skKeyRE.ReplaceAllString(redact(s, secrets...), "***"))
}

var skKeyRE = regexp.MustCompile(`sk-[A-Za-z0-9_-]+`)

// tenantReady reads ready from the body of GET /api/v1/tenants/{tenant}:
// {"tenant": {..., "ready": bool}} (internal/api/tenants.go).
func tenantReady(body string) (bool, error) {
	var b struct {
		Tenant *struct {
			Ready bool `json:"ready"`
		} `json:"tenant"`
	}
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		return false, fmt.Errorf("decode the tenant: %w", err)
	}
	if b.Tenant == nil {
		return false, fmt.Errorf("no key tenant in %s", truncate(body))
	}
	return b.Tenant.Ready, nil
}

// expect fails the test unless the call answers want, and returns the body.
func (c apiCaller) expect(want int, method, path, body string) string {
	c.t.Helper()
	st, out := c.call(method, path, body)
	if st != want {
		c.t.Errorf("%s %s as %s: want %d; got %d %s", method, path, c.who, want, st, truncate(out))
	}
	return out
}

// expectCode is expect that also checks the closed error code of the body.
func (c apiCaller) expectCode(want int, code, method, path, body string) {
	c.t.Helper()
	out := c.expect(want, method, path, body)
	var b struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(out), &b) != nil || b.Error.Code != code {
		c.t.Errorf("%s %s as %s: want error code %s; got %s", method, path, c.who, code, truncate(out))
	}
}

// apiScenario (c9) runs, with an administrator, a tenant administrator, a
// viewer and a plain member of the tenant equipe-e2e (created through the
// administration API of Keycloak, never through a shared account): the tenant
// is created by the API and shows in `jazo tenant list`; a key made by the API
// gets a completion from the gateway and its call shows in the journal with
// end_user; every role sees exactly what it may; an identity token is refused;
// a key revoked twice, a Role deleted by hand (a tenant created before J3b)
// and the metrics are checked. The tenant stays for the journey of the
// console (c10); (c11) deletes it through the API.
func apiScenario(t *testing.T, e *productEnv) {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	if ce.kcPassword == "" {
		t.Skip("(c2) did not read the Keycloak password")
	}
	base, err := consoleURL(e.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Fatal(err)
	}

	adminSession := consoleUserSession(t, e, kcUser, "e2e-scn-adm-", "platform-admins")
	admin := apiCaller{t, e, base, adminSession.access, "platform administrator"}

	// The tenant is created by the API here, used by the journey of the
	// console in Chromium (c10), then deleted by the API in (c11), which also
	// covers a step that failed on the way.
	e.scenario = scenarioState{}
	st, body := admin.call(http.MethodPost, "/api/v1/tenants", fmt.Sprintf(
		`{"name":%q,"displayName":"Équipe e2e","tokenQuotaPerMonth":%d,"gpuQuota":%q,"allowedModels":[%q]}`,
		scenarioTenant, scenarioTokenQuota, scenarioGPUQuota, modelAlias))
	if st != http.StatusCreated {
		t.Fatalf("POST /tenants as platform administrator: want 201; got %d %s", st, truncate(body))
	}
	e.scenario.created = true
	ok, last := poll(ctx, time.Minute, 3*time.Second, func() (bool, string) {
		out, err := e.jazo(t, time.Minute, "tenant", "list")
		if err != nil {
			return false, fmt.Sprintf("jazo tenant list: %v", err)
		}
		return tableHasRow(out, scenarioTenant), truncate(out)
	})
	if !ok {
		t.Fatalf("jazo tenant list does not show %s a minute after its creation by the API: %s", scenarioTenant, last)
	}

	// The Keycloak groups of the tenant exist once the operator has made it Ready.
	ok, last = poll(ctx, scenarioReadyWait, 3*time.Second, func() (bool, string) {
		st, body, err := admin.try(http.MethodGet, "/api/v1/tenants/"+scenarioTenant, "")
		if err != nil {
			return false, err.Error()
		}
		ready, err := tenantReady(body)
		return st == http.StatusOK && err == nil && ready, fmt.Sprintf("%d %s", st, truncate(body))
	})
	if !ok {
		t.Fatalf("tenant %s is not Ready %s after its creation: %s", scenarioTenant, scenarioReadyWait, last)
	}
	e.scenario.ready = true

	tenantAdminSession := consoleUserSession(t, e, kcUser, "e2e-scn-tadm-", tenantAdminGroup(scenarioTenant))
	tenantAdminTok, idToken := tenantAdminSession.access, tenantAdminSession.id
	viewerTok, _ := consoleUserTokens(t, e, kcUser, "e2e-scn-view-", "tenants/"+scenarioTenant+"/"+scenarioTenant+".viewers")
	memberTok, _ := consoleUserTokens(t, e, kcUser, "e2e-scn-memb-", "tenants/"+scenarioTenant)
	tadmin := apiCaller{t, e, base, tenantAdminTok, "tenant administrator"}
	viewer := apiCaller{t, e, base, viewerTok, "viewer"}
	member := apiCaller{t, e, base, memberTok, "member"}

	// The frame of the console « Vues Grafana » with the Keycloak session of
	// the console login (J3c, D38): Grafana signs the platform administrator
	// in through redirects only and serves the view in kiosk mode; it refuses
	// the tenant administrator.
	checkGrafanaFrame(t, e, "c9", "platform administrator", adminSession, true, 0)
	checkGrafanaFrame(t, e, "c9", "tenant administrator", tenantAdminSession, false, 0)

	// A key made by the API: its value gets a completion from the gateway.
	keyPath := "/api/v1/tenants/" + scenarioTenant + "/keys"
	value := scenarioKey(t, admin, keyPath, "e2e-scn")
	r, err := chatWith(ctx, e.hc, e.apiURL, value, modelAlias, 16, map[string]string{customerHeader: scenarioEndUser})
	if err != nil {
		t.Fatalf("chat with the key made by the API: %s", mask(err.Error(), value))
	}
	if r.Status != http.StatusOK || strings.TrimSpace(r.Reply) == "" {
		t.Fatalf("chat with the key made by the API: want 200 and a reply; got %s", mask(r.String(), value))
	}

	// The call is in the journal, with end_user for the platform administrator.
	auditPath := "/api/v1/audit?tenant=" + scenarioTenant + "&limit=50"
	ok, last = poll(ctx, scenarioAuditWait, 5*time.Second, func() (bool, string) {
		st, body, err := admin.try(http.MethodGet, auditPath, "")
		if err != nil {
			return false, err.Error()
		}
		var list struct {
			Entries []map[string]any `json:"entries"`
		}
		if st != http.StatusOK || json.Unmarshal([]byte(body), &list) != nil {
			return false, fmt.Sprintf("%d %s", st, truncate(body))
		}
		for _, en := range list.Entries {
			if en["end_user"] == scenarioEndUser && en["tenant"] == scenarioTenant && en["key"] == scenarioKeyAlias && en["status"] == "success" {
				return true, "found"
			}
		}
		return false, fmt.Sprintf("%d entries, none for end_user %s", len(list.Entries), scenarioEndUser)
	})
	if !ok {
		t.Errorf("GET %s as platform administrator: want the call with end_user %s within %s; last: %s", auditPath, scenarioEndUser, scenarioAuditWait, last)
	}

	// Tenant administrator: its tenant only, the journal without end_user,
	// nothing platform-wide.
	var list struct {
		Tenants []struct{ Name string } `json:"tenants"`
	}
	if out := tadmin.expect(http.StatusOK, http.MethodGet, "/api/v1/tenants", ""); json.Unmarshal([]byte(out), &list) != nil ||
		len(list.Tenants) != 1 || list.Tenants[0].Name != scenarioTenant {
		t.Errorf("GET /tenants as tenant administrator: want exactly %s; got %s", scenarioTenant, truncate(out))
	}
	tadmin.expectCode(http.StatusNotFound, "not_found", http.MethodGet, "/api/v1/tenants/default", "")
	if out := tadmin.expect(http.StatusOK, http.MethodGet, auditPath, ""); strings.Contains(out, "end_user") || !strings.Contains(out, scenarioKeyAlias) {
		t.Errorf("GET %s as tenant administrator: want the entries of the call without end_user; got %s", auditPath, truncate(out))
	}
	tadmin.expectCode(http.StatusForbidden, "forbidden", http.MethodPost, "/api/v1/tenants", `{"name":"e2e-other"}`)
	var m struct {
		Currency   string   `json:"currency"`
		TokenQuota *int64   `json:"tokenQuota"`
		GPUQuota   *float64 `json:"gpuQuota"`
	}
	out := tadmin.expect(http.StatusOK, http.MethodGet, "/api/v1/tenants/"+scenarioTenant+"/metrics", "")
	if json.Unmarshal([]byte(out), &m) != nil || m.Currency != "EUR" || m.TokenQuota == nil || *m.TokenQuota != scenarioTokenQuota ||
		m.GPUQuota == nil || *m.GPUQuota != 1 {
		t.Errorf("GET /tenants/%s/metrics as tenant administrator: want currency EUR, tokenQuota %d, gpuQuota 1; got %s", scenarioTenant, scenarioTokenQuota, truncate(out))
	}

	// Viewer: reads its tenant, not the journal, no key.
	viewer.expect(http.StatusOK, http.MethodGet, "/api/v1/tenants/"+scenarioTenant, "")
	viewer.expectCode(http.StatusForbidden, "forbidden", http.MethodGet, auditPath, "")
	viewer.expectCode(http.StatusForbidden, "forbidden", http.MethodPost, keyPath, `{"name":"e2e-scn-viewer"}`)

	// A member of the tenant group without a role: /me, /version and the
	// description of the API, and 403 on everything else.
	member.expect(http.StatusOK, http.MethodGet, "/api/v1/me", "")
	member.expect(http.StatusOK, http.MethodGet, "/api/v1/version", "")
	member.expect(http.StatusOK, http.MethodGet, "/api/v1/openapi.yaml", "")
	for _, c := range [][2]string{
		{http.MethodGet, "/api/v1/tenants"}, {http.MethodGet, "/api/v1/tenants/" + scenarioTenant},
		{http.MethodGet, keyPath}, {http.MethodPost, keyPath}, {http.MethodGet, "/api/v1/catalog"},
		{http.MethodGet, "/api/v1/models"}, {http.MethodGet, auditPath}, {http.MethodGet, "/api/v1/audit/erasures"},
		{http.MethodGet, "/api/v1/tenants/" + scenarioTenant + "/metrics"}, {http.MethodGet, "/api/v1/metrics/overview"},
		{http.MethodPost, "/api/v1/tenants"}, {http.MethodDelete, "/api/v1/tenants/" + scenarioTenant},
		{http.MethodPatch, "/api/v1/tenants/" + scenarioTenant}, {http.MethodPost, "/api/v1/models"},
		{http.MethodDelete, "/api/v1/models/e2e-member"}, {http.MethodGet, "/api/v1/tenants/" + scenarioTenant + "/models"},
		{http.MethodPost, "/api/v1/tenants/" + scenarioTenant + "/models"},
		{http.MethodDelete, "/api/v1/tenants/" + scenarioTenant + "/models/e2e-member"},
		{http.MethodDelete, keyPath + "/e2e-scn"},
	} {
		body := ""
		if c[0] != http.MethodGet {
			body = `{"name":"e2e-member"}`
		}
		member.expectCode(http.StatusForbidden, "forbidden", c[0], c[1], body)
	}

	// An identity token is not an access token for the API.
	if idToken == "" {
		t.Error("the login of the tenant administrator returned no identity token")
	} else {
		bad := apiCaller{t, e, base, idToken, "identity token"}
		bad.expectCode(http.StatusUnauthorized, "unauthenticated", http.MethodGet, "/api/v1/me", "")
	}

	// A key revoked twice: the gateway refuses the value; the second DELETE
	// answers 200 while the operator's finalizer still holds the object, 404
	// once it is gone; any other answer is a defect.
	admin.expect(http.StatusOK, http.MethodDelete, keyPath+"/e2e-scn", "")
	st, body = admin.call(http.MethodDelete, keyPath+"/e2e-scn", "")
	if st != http.StatusOK && st != http.StatusNotFound {
		t.Errorf("second DELETE %s/e2e-scn: want 200 (still being deleted) or 404 (gone); got %d %s", keyPath, st, truncate(body))
	} else {
		t.Logf("second DELETE of the same key: %d", st)
	}
	ok, last = poll(ctx, time.Minute, 5*time.Second, func() (bool, string) {
		st, body, err := apiSend(ctx, e.hc, http.MethodGet, e.apiURL+"/v1/models", value, "", 30*time.Second)
		if err != nil {
			return false, mask(err.Error(), value)
		}
		return is4xx(st), fmt.Sprintf("%d %s", st, mask(body, value))
	})
	if !ok {
		t.Errorf("the revoked key is still accepted by the gateway 1m after DELETE: %s", last)
	}

	// The Role of the API in the tenant namespace, deleted by hand (as in a
	// tenant created before J3b): the operator recreates it, and a key can be
	// made through the API again.
	ns := "tenant-" + scenarioTenant
	if out, err := kubectl(ctx, e.kubeconfig, "-n", ns, "delete", "role", apiRoleName); err != nil {
		t.Fatalf("delete Role %s/%s: %v: %s", ns, apiRoleName, err, truncate(out))
	}
	ok, last = poll(ctx, apiRoleWait, 3*time.Second, func() (bool, string) {
		out, err := kubectl(ctx, e.kubeconfig, "-n", ns, "get", "role", apiRoleName, "-o", "name")
		return err == nil && strings.Contains(out, apiRoleName), fmt.Sprintf("%v: %s", err, truncate(out))
	})
	if !ok {
		t.Errorf("Role %s/%s not recreated by the operator within %s: %s", ns, apiRoleName, apiRoleWait, last)
	}
	value2 := scenarioKey(t, admin, keyPath, "e2e-scn2")
	_ = value2
	admin.expect(http.StatusOK, http.MethodDelete, keyPath+"/e2e-scn2", "")
}

// scenarioState is what (c9) leaves to (c10) and (c11): whether it created
// the tenant equipe-e2e, whether the tenant became Ready, and whether (c11)
// deleted it.
type scenarioState struct {
	created, ready, deleted bool
}

// apiScenarioDeletion (c11) ends the scenario of (c9) once the journey of the
// console (c10) has used equipe-e2e: the platform administrator deletes the
// tenant through the API (a wrong confirmation refused), and `jazo tenant
// list` no longer shows it. A tenant (c9) created but (c11) could not delete
// is removed by the CLI.
func apiScenarioDeletion(t *testing.T, e *productEnv) {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	if !e.scenario.created {
		t.Skip("(c9) did not create " + scenarioTenant)
	}
	t.Cleanup(func() {
		if !e.scenario.deleted {
			if out, err := e.jazo(t, 3*time.Minute, "tenant", "delete", scenarioTenant, "--yes"); err != nil {
				t.Logf("cleanup: jazo tenant delete %s: %v: %s", scenarioTenant, err, truncate(out))
			}
		}
	})
	base, err := consoleURL(e.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	if ce.kcPassword == "" {
		t.Fatal("(c2) did not read the Keycloak password")
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Fatal(err)
	}
	admin := apiCaller{t, e, base, consoleUser(t, e, kcUser, "e2e-scn-del-", "platform-admins"), "platform administrator"}

	// The platform administrator deletes the tenant through the API.
	admin.expectCode(http.StatusBadRequest, "invalid_request", http.MethodDelete, "/api/v1/tenants/"+scenarioTenant, `{"confirm":"autre"}`)
	admin.expect(http.StatusOK, http.MethodDelete, "/api/v1/tenants/"+scenarioTenant, `{"confirm":"`+scenarioTenant+`"}`)
	e.scenario.deleted = true
	ok, last := poll(ctx, 2*time.Minute, 5*time.Second, func() (bool, string) {
		out, err := e.jazo(t, time.Minute, "tenant", "list")
		if err != nil {
			return false, fmt.Sprintf("jazo tenant list: %v", err)
		}
		return !tableHasRow(out, scenarioTenant), truncate(out)
	})
	if !ok {
		t.Errorf("jazo tenant list still shows %s 2 min after DELETE /tenants/%s: %s", scenarioTenant, scenarioTenant, last)
	}

	logAPIFootprint(t, e)
}

// scenarioKey makes the key name through the API and returns its value, never
// logged.
func scenarioKey(t *testing.T, c apiCaller, keyPath, name string) string {
	t.Helper()
	st, body := c.call(http.MethodPost, keyPath, `{"name":"`+name+`"}`)
	var made struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if st != http.StatusCreated || json.Unmarshal([]byte(body), &made) != nil || made.Name != name || made.Value == "" {
		t.Fatalf("POST %s (%s) as %s: want 201 with the value; got %d %s", keyPath, name, c.who, st, mask(body, made.Value))
	}
	return made.Value
}

// afterUpgradeAPI re-checks, once `jazo upgrade` is done, that jazo-api
// answers an administrator (/version and the list of tenants), that the
// console page and Grafana still answer as the browser needs them, and that
// the frame of the console still signs the administrator in to Grafana. The
// pods may still be rolling and Keycloak restarting: the whole check is
// bounded.
func afterUpgradeAPI(t *testing.T, e *productEnv) {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	if ce.kcPassword == "" {
		t.Log("jazo-api after the upgrade: not checked ((c2) did not read the Keycloak password)")
		return
	}
	base, err := consoleURL(e.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Fatal(err)
	}
	// One user, created once (Keycloak may still be restarting: only the
	// creation that failed before the user existed is retried), then the login.
	var name, password string
	ok, last := poll(ctx, 3*time.Minute, 10*time.Second, func() (bool, string) {
		n, p, cleanup, err := newRealmUser(ctx, e, kcUser, "e2e-after-up-", "platform-admins")
		if cleanup != nil {
			t.Cleanup(func() {
				if err := cleanup(); err != nil {
					t.Error(err)
				}
			})
		}
		if err != nil {
			// A user that exists but could not join its group is not retried.
			return cleanup != nil, err.Error()
		}
		name, password = n, p
		return true, "user created"
	})
	if !ok || name == "" {
		t.Errorf("jazo-api after the upgrade: no administrator user within 3 min: %s", last)
		return
	}
	var session consoleSession
	ok, last = poll(ctx, 3*time.Minute, 10*time.Second, func() (bool, string) {
		s, err := consoleLogin(ctx, e, name, password)
		if err != nil {
			return false, redact(err.Error(), password)
		}
		session = s
		return true, "token obtained"
	})
	if !ok {
		t.Errorf("jazo-api after the upgrade: no administrator token within 3 min: %s", last)
		return
	}
	admin := apiCaller{t, e, base, session.access, "platform administrator"}
	for _, path := range []string{"/api/v1/version", "/api/v1/tenants"} {
		ok, last := poll(ctx, 2*time.Minute, 5*time.Second, func() (bool, string) {
			st, body, err := apiSend(ctx, e.hc, http.MethodGet, admin.base+path, admin.token, "", 30*time.Second)
			if err != nil {
				return false, err.Error()
			}
			return st == http.StatusOK, fmt.Sprintf("%d %s", st, truncate(body))
		})
		if !ok {
			t.Errorf("GET %s as platform administrator after the upgrade: want 200 within 2 min; last: %s", path, last)
			continue
		}
		t.Logf("jazo-api after the upgrade: GET %s as platform administrator: 200", path)
	}
	// The console page, its configuration and Grafana framed by it (J3c):
	// Grafana got its new values from the HelmRelease, and may still roll.
	checkConsoleFrontDoor(t, e, "upgrade", 3*time.Minute)
	checkGrafanaFrame(t, e, "upgrade", "platform administrator", session, true, 3*time.Minute)
}

var workingSetRE = regexp.MustCompile(`^\S+\s+\S+\s+(\d+(?:Ki|Mi|Gi))\s*$`)

// workingSetOf reads the memory column of `kubectl top pod --no-headers`, or
// "unavailable" when there is none (no metrics server, no pod).
func workingSetOf(out string) string {
	var sets []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if m := workingSetRE.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			sets = append(sets, m[1])
		}
	}
	if len(sets) == 0 {
		return "unavailable"
	}
	return strings.Join(sets, ", ")
}

// splitImageRef returns the repository and the tag of "host[:port]/repo:tag".
func splitImageRef(image string) (repo, tag string, ok bool) {
	if strings.Contains(image, "@") {
		return "", "", false
	}
	_, rest, found := strings.Cut(image, "/")
	if !found {
		return "", "", false
	}
	i := strings.LastIndex(rest, ":")
	if i < 0 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

// manifestSize adds up the sizes of an image manifest (config and layers). For
// an index it returns the digest of its first manifest to read next.
func manifestSize(raw []byte) (size int64, next string, err error) {
	var m struct {
		Config struct {
			Size int64 `json:"size"`
		} `json:"config"`
		Layers []struct {
			Size int64 `json:"size"`
		} `json:"layers"`
		Manifests []struct {
			Digest string `json:"digest"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return 0, "", fmt.Errorf("decode manifest: %w", err)
	}
	if len(m.Manifests) > 0 {
		return 0, m.Manifests[0].Digest, nil
	}
	if len(m.Layers) == 0 {
		return 0, "", fmt.Errorf("manifest without layers or manifests")
	}
	size = m.Config.Size
	for _, l := range m.Layers {
		size += l.Size
	}
	return size, "", nil
}

// registryImageSize reads the compressed size of image from the registry the
// e2e cluster pushes to, published on 127.0.0.1:<registryHostPort>.
func registryImageSize(ctx context.Context, image string, registryHostPort int) (int64, error) {
	repo, tag, ok := splitImageRef(image)
	if !ok {
		return 0, fmt.Errorf("image %q has no repository and tag", image)
	}
	ref := tag
	for range 2 {
		u := fmt.Sprintf("http://127.0.0.1:%d/v2/%s/manifests/%s", registryHostPort, repo, ref)
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			cancel()
			return 0, err
		}
		req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			return 0, err
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		cancel()
		if rerr != nil || resp.StatusCode != http.StatusOK {
			return 0, fmt.Errorf("GET %s: status %d, %v", u, resp.StatusCode, rerr)
		}
		size, next, err := manifestSize(raw)
		if err != nil {
			return 0, err
		}
		if next == "" {
			return size, nil
		}
		ref = next
	}
	return 0, fmt.Errorf("manifest of %s: an index of indexes", image)
}

// registryHostPort is the port of the e2e registry on the host (test/e2e/jazo.yaml).
const registryHostPort = 5112

// logAPIFootprint logs one line with the memory of the pods of jazo-api and
// the size of its image, for the documents: values only, no secret.
func logAPIFootprint(t *testing.T, e *productEnv) {
	t.Helper()
	ctx := e.ctx
	mem := "unavailable"
	if out, err := kubectl(ctx, e.kubeconfig, "-n", apiNS, "top", "pod", "-l", "app.kubernetes.io/name=jazo-api", "--no-headers"); err == nil {
		mem = workingSetOf(out)
	}
	size := "unavailable"
	if image, err := kubectl(ctx, e.kubeconfig, "-n", apiNS, "get", "deploy", "jazo-api", "-o", "jsonpath={.spec.template.spec.containers[0].image}"); err == nil && image != "" {
		if n, err := registryImageSize(ctx, image, registryHostPort); err == nil {
			size = fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
		}
	}
	t.Logf("jazo-api footprint: memory=%s, image=%s", mem, size)
}

// The quota the platform administrator sets on default through the API just
// before the upgrade, and the annotation the installer records on that Tenant.
const (
	upgradeAPIQuota   = 9000000000000
	offeredAnnotation = `{.metadata.annotations.jazo\.ai/shared-models-offered}`
)

// apiPatchDefaultQuota sends a successful PATCH /api/v1/tenants/default as a
// platform administrator (tokenQuotaPerMonth) and checks that the API write
// left the installer's annotation in place. jazo-api writes under its own
// field manager: the next install or upgrade must neither undo the quota nor
// find the annotation gone. It reports whether the write was made (false when
// the Keycloak password of (c2) is not known).
func apiPatchDefaultQuota(t *testing.T, e *productEnv) bool {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	if ce.kcPassword == "" {
		t.Log("API write to default before the upgrade: not done ((c2) did not read the Keycloak password)")
		return false
	}
	base, err := consoleURL(e.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := consoleUserTokens(t, e, kcUser, "e2e-pre-up-", "platform-admins")
	admin := apiCaller{t, e, base, tok, "platform administrator"}
	if out, err := kubectl(ctx, e.kubeconfig, "get", "tenant", "default", "-o", "jsonpath="+offeredAnnotation); err != nil || out == "" {
		t.Fatalf("Tenant default before the API write: want the annotation jazo.ai/shared-models-offered: %v: %q", err, out)
	}
	admin.expect(http.StatusOK, http.MethodPatch, "/api/v1/tenants/default", fmt.Sprintf(`{"tokenQuotaPerMonth":%d}`, upgradeAPIQuota))
	if out, err := kubectl(ctx, e.kubeconfig, "get", "tenant", "default", "-o", "jsonpath="+offeredAnnotation); err != nil || out == "" {
		t.Errorf("Tenant default after the API write: the annotation jazo.ai/shared-models-offered is gone: %v: %q", err, out)
	}
	return true
}

// checkDefaultKeptAPIWrite checks, after the upgrade, that the Tenant default
// still has the quota of the API write and still carries the annotation.
func checkDefaultKeptAPIWrite(t *testing.T, e *productEnv) {
	t.Helper()
	out, err := kubectl(e.ctx, e.kubeconfig, "get", "tenant", "default", "-o", "jsonpath={.spec.tokenQuotaPerMonth}")
	if err != nil || out != fmt.Sprint(upgradeAPIQuota) {
		t.Errorf("Tenant default after the upgrade: tokenQuotaPerMonth want %d (set through the API); got %q (%v)", upgradeAPIQuota, out, err)
	}
	if out, err := kubectl(e.ctx, e.kubeconfig, "get", "tenant", "default", "-o", "jsonpath="+offeredAnnotation); err != nil || out == "" {
		t.Errorf("Tenant default after the upgrade: the annotation jazo.ai/shared-models-offered is gone: %v: %q", err, out)
	}
}
