// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// Delivery of jazo-api (J3b, product/api, ADR 0011): the image pushed by
// `jazo install` runs in jazo-console, the Gateway routes console.<domain> to
// it, and the NetworkPolicy keeps every other pod out. The server refuses
// every token until the authentication task: only /healthz answers.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/operator/common"
)

const (
	apiNS          = "jazo-console"
	apiServiceHost = "jazo-api.jazo-console.svc"
	// The Gateway programs a new route within seconds; Flux already waited
	// for product-api (wait: true), so this only absorbs that delay.
	apiRouteWait = 2 * time.Minute
)

// apiProbeScript resolves the Service of jazo-api, connects to its port and
// GETs /healthz. A refused or timed-out connection prints "blocked"; any
// other failure (DNS, routing) prints "error", which no expectation accepts
// as a block.
const apiProbeScript = `
import socket, urllib.request
def classify(e):
    if isinstance(e, (ConnectionRefusedError, TimeoutError, socket.timeout)):
        return "blocked " + type(e).__name__
    return "error " + type(e).__name__
try:
    print("dns-api ok", socket.gethostbyname("` + apiServiceHost + `"))
except Exception as e:
    print("dns-api error", type(e).__name__)
s = socket.socket(); s.settimeout(5)
try:
    s.connect(("` + apiServiceHost + `", 8080)); print("api-service open")
except Exception as e:
    print("api-service", classify(e))
finally:
    s.close()
try:
    urllib.request.urlopen("http://` + apiServiceHost + `:8080/healthz", timeout=5); print("api-http 200")
except Exception as e:
    print("api-http", classify(e.reason) if isinstance(getattr(e, "reason", None), BaseException) else classify(e))
`

// apiDelivered checks, in this order, that jazo-api answers through the
// Gateway on console.<domain> (healthz without token, 401 unauthenticated
// under /api/v1), that the console page, its public configuration and the
// headers of Grafana are what the browser needs (consoleFrontDoor), and that
// a pod of the tenant default does not reach it in the cluster.
func apiDelivered(t *testing.T, e *productEnv) {
	ctx := e.ctx
	base, err := consoleURL(e.apiURL)
	if err != nil {
		t.Fatal(err)
	}

	var status int
	var body string
	if ok, last := poll(ctx, apiRouteWait, 5*time.Second, func() (bool, string) {
		var err error
		if status, body, err = getBody(ctx, e.hc, base+"/healthz"); err != nil {
			return false, err.Error()
		}
		return status == http.StatusOK, fmt.Sprintf("%d %q", status, body)
	}); !ok {
		t.Fatalf("GET %s/healthz: want 200 within %s, last: %s", base, apiRouteWait, last)
	}
	if strings.TrimSpace(body) != "ok" {
		t.Errorf("GET %s/healthz: body %q, want ok", base, body)
	}

	// Without a token everything under /api/v1 is refused, whatever the path
	// (ADR 0011): 401 and the closed error code.
	status, body, err = getBody(ctx, e.hc, base+"/api/v1/version")
	if err != nil {
		t.Fatalf("GET %s/api/v1/version: %v", base, err)
	}
	var apiErr struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if status != http.StatusUnauthorized || json.Unmarshal([]byte(body), &apiErr) != nil || apiErr.Error.Code != "unauthenticated" {
		t.Errorf("GET %s/api/v1/version without token: want 401 and code unauthenticated, got %d %q", base, status, body)
	}

	// The console as a browser meets it, and Grafana as the frame of the
	// console meets it (J3c, D37, D38).
	checkConsoleFrontDoor(t, e, "c3", apiRouteWait)

	// From a pod of tenant-default the Service does not answer: the default
	// deny of the tenant namespace and the NetworkPolicy jazo-api both block
	// it. The same probe from jazo-chat, which has no default deny, is
	// blocked by the NetworkPolicy of jazo-api alone.
	for _, ns := range []string{common.TenantNamespace("default"), chatNS} {
		apiUnreachableFrom(t, e, ns)
	}
}

// apiUnreachableFrom runs apiProbeScript in a pod of namespace ns (the image
// of Open WebUI, which has python3) and expects a blocked connection.
func apiUnreachableFrom(t *testing.T, e *productEnv, ns string) {
	t.Helper()
	ctx := e.ctx
	image, err := kubectl(ctx, e.kubeconfig, "-n", chatNS, "get", "deploy", "open-webui", "-o", "jsonpath={.spec.template.spec.containers[0].image}")
	if err != nil || image == "" {
		t.Errorf("Open WebUI image: %v: %q", err, image)
		return
	}
	// A name of its own per run: a pod left by a kept run never makes kubectl
	// run fail with AlreadyExists.
	probe := fmt.Sprintf("e2e-api-probe-%d", time.Now().Unix())
	if out, err := kubectl(ctx, e.kubeconfig, "-n", ns, "run", probe, "--image", image, "--image-pull-policy", "IfNotPresent",
		"--restart", "Never", "--labels", "app.kubernetes.io/name=e2e-api-probe", "--command", "--", "python3", "-c", apiProbeScript); err != nil {
		t.Errorf("kubectl run %s in %s: %v: %s", probe, ns, err, out)
		return
	}
	defer func() {
		if out, err := kubectl(context.Background(), e.kubeconfig, "-n", ns, "delete", "pod", probe, "--wait=false"); err != nil {
			t.Logf("delete pod %s/%s: %v: %s", ns, probe, err, out)
		}
	}()
	ok, last := poll(ctx, probePodWait, 5*time.Second, func() (bool, string) {
		phase, err := kubectl(ctx, e.kubeconfig, "-n", ns, "get", "pod", probe, "-o", "jsonpath={.status.phase}")
		if err != nil {
			return false, err.Error()
		}
		return phase == "Succeeded" || phase == "Failed", "phase " + phase
	})
	if !ok {
		t.Errorf("pod %s/%s not finished within %s; last: %s", ns, probe, probePodWait, last)
		return
	}
	out, err := kubectl(ctx, e.kubeconfig, "-n", ns, "logs", probe)
	logOutput(t, "from a pod of "+ns+": ", out)
	if err != nil {
		t.Errorf("logs of %s/%s: %v", ns, probe, err)
		return
	}
	got := probeLines(out)
	if !strings.HasPrefix(got["dns-api"], "ok ") {
		t.Errorf("from a pod of %s: %s does not resolve (%q): the block cannot be told apart from DNS", ns, apiServiceHost, got["dns-api"])
	}
	for _, k := range []string{"api-service", "api-http"} {
		if !strings.HasPrefix(got[k], "blocked ") {
			t.Errorf("from a pod of %s: %s = %q, want a refused or timed-out connection (NetworkPolicy jazo-api)", ns, k, got[k])
		}
	}
}

// consoleURL derives the console endpoint from the api endpoint of the
// state: same domain and port, host console.<domain>.
func consoleURL(apiURL string) (string, error) {
	u, err := url.Parse(apiURL)
	if err != nil {
		return "", err
	}
	host, ok := strings.CutPrefix(u.Hostname(), "api.")
	if !ok {
		return "", fmt.Errorf("api endpoint %q has no api. host", apiURL)
	}
	port := u.Port()
	u.Host = "console." + host
	if port != "" {
		u.Host += ":" + port
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// getBody GETs u without any credential and returns the status and body.
func getBody(ctx context.Context, hc *http.Client, u string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, string(b), err
}

const (
	consoleClientID = "jazo-console"
	// consoleRepairWait: Flux reconciles keycloak-clients on request, then
	// the Job waits for Keycloak and runs a few kcadm.sh JVMs.
	consoleRepairWait = 8 * time.Minute
)

// consoleIdentity (c4) checks the identity of the console: the OIDC
// discovery document of Keycloak carries the public port, a member of
// tenants/default/default.admins gets by the authorization code flow with
// PKCE an access token for jazo-api with its role group, and the client
// jazo-console is recreated with its two mappers by the Job console-client
// after its deletion.
func consoleIdentity(t *testing.T, e *productEnv) {
	t.Helper()
	oidcDiscovery(t, e)
	ctx, ce := e.ctx, &e.chat
	if ce.kcPassword == "" {
		t.Skip("(c2) did not read the Keycloak password")
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Fatal(err)
	}
	adminToken := func() (string, error) {
		tok, err := keycloakAdminToken(ctx, e, kcUser, ce.kcPassword)
		if err != nil {
			return "", errors.New(redact(err.Error(), ce.kcPassword))
		}
		return tok, nil
	}
	adm, err := adminToken()
	if err != nil {
		t.Fatal(err)
	}

	suffix := make([]byte, 4)
	secret := make([]byte, 24)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	name := "e2e-console-" + hex.EncodeToString(suffix)
	email := name + "@example.org"
	password := hex.EncodeToString(secret) + "Aa1!"
	group := tenantAdminGroup("default")

	uid, err := createRealmUserIn(ctx, e, adm, name, email, password, group)
	if uid != "" {
		defer func() {
			// The admin token lives 60 s: take a new one for the cleanup.
			tok, err := adminToken()
			if err == nil {
				var st int
				var raw []byte
				st, raw, err = keycloakAdmin(context.WithoutCancel(ctx), e, tok, http.MethodDelete, "/admin/realms/jazo/users/"+uid, nil)
				if err == nil && st/100 != 2 {
					err = fmt.Errorf("status %d: %s", st, truncate(string(raw)))
				}
			}
			if err != nil {
				t.Errorf("console user: delete %s from Keycloak: %v", name, err)
			}
		}()
	}
	if err != nil {
		t.Fatalf("console user: %s", redact(err.Error(), password))
	}
	t.Logf("console user: %s created in the realm jazo (group %s)", name, group)

	tok, err := consoleToken(ctx, e, name, password)
	if err != nil {
		t.Fatalf("console token of %s: %s", name, redact(err.Error(), password))
	}
	checkConsoleClaims(t, tok, group)

	consoleClientRepair(t, e, adminToken)
}

// tenantAdminGroup is the Keycloak group (without leading slash) of the
// administrators of tenant name (internal/operator/tenant.AdminGroupPath).
func tenantAdminGroup(name string) string { return "tenants/" + name + "/" + name + ".admins" }

// oidcDiscovery checks that the discovery document of the realm jazo, read
// through the public auth endpoint, carries the public port in the issuer
// and the endpoints (token, jwks, userinfo: a console behind the port 8443 needs them).
func oidcDiscovery(t *testing.T, e *productEnv) {
	t.Helper()
	base := e.chat.authURL + "/realms/jazo"
	status, body, err := getBody(e.ctx, e.hc, base+"/.well-known/openid-configuration")
	if err != nil || status != http.StatusOK {
		t.Errorf("GET %s/.well-known/openid-configuration: %v, status %d: %s", base, err, status, truncate(body))
		return
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Errorf("decode the discovery document: %v", err)
		return
	}
	if u, err := url.Parse(e.chat.authURL); err != nil || u.Port() == "" {
		t.Errorf("auth endpoint %q has no port: the check below would prove nothing (%v)", e.chat.authURL, err)
	}
	endpoints := []string{"issuer", "authorization_endpoint", "token_endpoint", "jwks_uri", "userinfo_endpoint"}
	for _, k := range endpoints {
		v, _ := doc[k].(string)
		if v != base && !strings.HasPrefix(v, base+"/") {
			t.Errorf("discovery %s = %q, want it under %s (with the port)", k, v, base)
		}
	}

	// Keycloak builds the endpoints from the forwarded headers: the route
	// auth pins the host and port and drops the prefix, so what a client
	// sends must not show in the document.
	req, err := http.NewRequestWithContext(e.ctx, http.MethodGet, base+"/.well-known/openid-configuration", nil)
	if err != nil {
		t.Errorf("discovery with forged headers: %v", err)
		return
	}
	req.Header.Set("X-Forwarded-Host", "evil.example")
	req.Header.Set("X-Forwarded-Port", "9999")
	req.Header.Set("X-Forwarded-Prefix", "/evil")
	resp, err := e.hc.Do(req)
	if err != nil {
		t.Errorf("discovery with forged headers: %v", err)
		return
	}
	forged, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("discovery with forged headers: status %d: %s", resp.StatusCode, truncate(string(forged)))
		return
	}
	for _, bad := range []string{"evil.example", ":9999", "/evil"} {
		if strings.Contains(string(forged), bad) {
			t.Errorf("discovery with forged X-Forwarded-* headers: the document contains %q: the route auth does not pin the forwarded headers", bad)
		}
	}
	var fdoc map[string]any
	if err := json.Unmarshal(forged, &fdoc); err != nil {
		t.Errorf("decode the discovery document with forged headers: %v", err)
		return
	}
	for _, k := range endpoints {
		if fdoc[k] != doc[k] {
			t.Errorf("discovery %s changes with forged headers: %v, want %v", k, fdoc[k], doc[k])
		}
	}
	t.Logf("OIDC discovery under %s: %s carry the public port, and client-supplied X-Forwarded-Host, -Port and -Prefix do not change them", base, strings.Join(endpoints, ", "))
}

// consoleToken logs user in on the client jazo-console like a browser would:
// authorization code flow with PKCE S256 (no client secret) through the
// Keycloak login form, redirect URI https://console.<domain>:<port>/auth/callback/
// (the only one the client accepts, D36),
// then the code is exchanged at the token endpoint. It returns the access
// token. Errors never carry the password; the caller redacts it anyway.
func consoleToken(ctx context.Context, e *productEnv, user, password string) (string, error) {
	access, _, err := consoleTokens(ctx, e, user, password)
	return access, err
}

// consoleTokens is consoleToken that also returns the identity token (id_token)
// of the same login, which the API must refuse.
func consoleTokens(ctx context.Context, e *productEnv, user, password string) (access, id string, err error) {
	s, err := consoleLogin(ctx, e, user, password)
	return s.access, s.id, err
}

// consoleSession is a login on the client jazo-console: its tokens, and the
// cookie jar holding the Keycloak session of the browser that made it.
type consoleSession struct {
	access, id string
	jar        *cookiejar.Jar
}

// consoleLogin is consoleTokens that also keeps the cookies of Keycloak: the
// session another client of the realm (Grafana, in the frame of the console)
// signs in with, without a form.
func consoleLogin(ctx context.Context, e *productEnv, user, password string) (consoleSession, error) {
	access, id, jar, err := consoleLoginJar(ctx, e, user, password)
	return consoleSession{access: access, id: id, jar: jar}, err
}

func consoleLoginJar(ctx context.Context, e *productEnv, user, password string) (access, id string, jar *cookiejar.Jar, err error) {
	base, err := consoleURL(e.apiURL)
	if err != nil {
		return "", "", nil, err
	}
	console, err := url.Parse(base)
	if err != nil {
		return "", "", nil, err
	}
	redirect := base + "/auth/callback/"
	jar, err = cookiejar.New(nil)
	if err != nil {
		return "", "", nil, err
	}
	// The redirect to the console is the answer wanted: stop there, the code
	// is in its Location.
	c := &http.Client{Transport: e.hc.Transport, Jar: jar, Timeout: 2 * time.Minute,
		CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			if req.URL.Host == console.Host {
				return http.ErrUseLastResponse
			}
			return nil
		}}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", nil, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	stateRaw := make([]byte, 16)
	if _, err := rand.Read(stateRaw); err != nil {
		return "", "", nil, err
	}
	state := hex.EncodeToString(stateRaw)

	oidc := e.chat.authURL + "/realms/jazo/protocol/openid-connect"
	q := url.Values{
		"client_id": {consoleClientID}, "response_type": {"code"}, "scope": {"openid"},
		"redirect_uri": {redirect}, "state": {state},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, oidc+"/auth?"+q.Encode(), nil)
	if err != nil {
		return "", "", nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", "", nil, fmt.Errorf("GET authorization endpoint: %w", err)
	}
	page, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", nil, fmt.Errorf("Keycloak login page %s: status %d: %s", resp.Request.URL.Path, resp.StatusCode, pageText(page))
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
		return "", "", nil, fmt.Errorf("no Keycloak login form at %s: %s", resp.Request.URL.Path, pageText(page))
	}
	form := url.Values{"username": {user}, "password": {password}, "credentialId": {""}}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, action, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", nil, errors.New("Keycloak login form action is not a URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = c.Do(req)
	if err != nil {
		return "", "", nil, fmt.Errorf("POST Keycloak login form: %s", redact(err.Error(), password))
	}
	page, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	loc, err := resp.Location()
	if err != nil || loc.Host != console.Host || loc.Path != "/auth/callback/" {
		return "", "", nil, fmt.Errorf("after the Keycloak form: want a redirect to %s, got status %d (%v): %s", redirect, resp.StatusCode, err, pageText(page))
	}
	if loc.Query().Get("state") != state {
		return "", "", nil, errors.New("the state of the redirect to the console differs from the one sent")
	}
	code := loc.Query().Get("code")
	if code == "" {
		return "", "", nil, fmt.Errorf("no code in the redirect to the console: error %q %q", loc.Query().Get("error"), loc.Query().Get("error_description"))
	}

	tokenForm := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {consoleClientID},
		"code": {code}, "redirect_uri": {redirect}, "code_verifier": {verifier},
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, oidc+"/token", strings.NewReader(tokenForm.Encode()))
	if err != nil {
		return "", "", nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = c.Do(req)
	if err != nil {
		return "", "", nil, fmt.Errorf("POST token endpoint: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil || out.AccessToken == "" {
		return "", "", nil, fmt.Errorf("token endpoint: status %d: %s", resp.StatusCode, truncate(redact(string(body), code)))
	}
	return out.AccessToken, out.IDToken, jar, nil
}

// jwtClaims decodes the payload of a JWT without verifying it: the test only
// reads what Keycloak put in the token.
func jwtClaims(token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims map[string]any
	return claims, json.Unmarshal(raw, &claims)
}

// stringList reads a claim that is a string or a list of strings.
func stringList(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, i := range x {
			if s, ok := i.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// checkConsoleClaims checks the claims of an access token of jazo-console
// for a member of group (path without leading slash): aud contains jazo-api,
// azp is jazo-console and groups is exactly the group, not its parents (the
// membership of a subgroup does not carry the one of its parent: that is
// what tells the role from the access to the chat).
func checkConsoleClaims(t *testing.T, token, group string) {
	t.Helper()
	claims, err := jwtClaims(token)
	if err != nil {
		t.Errorf("decode the console access token: %v", err)
		return
	}
	if aud := stringList(claims["aud"]); !slices.Contains(aud, "jazo-api") {
		t.Errorf("console access token: aud = %v, want it to contain jazo-api", aud)
	}
	if azp, _ := claims["azp"].(string); azp != consoleClientID {
		t.Errorf("console access token: azp = %q, want %s", azp, consoleClientID)
	}
	if got, want := stringList(claims["groups"]), []string{"/" + group}; !slices.Equal(got, want) {
		t.Errorf("console access token: groups = %v, want exactly %v", got, want)
	}
	t.Logf("console access token: aud %v, azp %v, groups %v", claims["aud"], claims["azp"], claims["groups"])
}

// consoleClientRepair deletes the client jazo-console through the admin API,
// then asks Flux to run the Job console-client again and waits for the
// client back with its two protocol mappers.
func consoleClientRepair(t *testing.T, e *productEnv, adminToken func() (string, error)) {
	t.Helper()
	ctx := e.ctx
	adm, err := adminToken()
	if err != nil {
		t.Errorf("console client repair: %v", err)
		return
	}
	clientID := func(tok string) (string, error) {
		st, raw, err := keycloakAdmin(ctx, e, tok, http.MethodGet, "/admin/realms/jazo/clients?clientId="+consoleClientID, nil)
		var cs []struct {
			ID string `json:"id"`
		}
		if err != nil || st != http.StatusOK || json.Unmarshal(raw, &cs) != nil {
			return "", fmt.Errorf("read the client %s: %v, status %d: %s", consoleClientID, err, st, truncate(string(raw)))
		}
		if len(cs) == 0 {
			return "", nil
		}
		return cs[0].ID, nil
	}
	id, err := clientID(adm)
	if err != nil || id == "" {
		t.Errorf("console client repair: client %s before the deletion: %v (id %q)", consoleClientID, err, id)
		return
	}
	if st, raw, err := keycloakAdmin(ctx, e, adm, http.MethodDelete, "/admin/realms/jazo/clients/"+id, nil); err != nil || st/100 != 2 {
		t.Errorf("console client repair: delete the client: %v, status %d: %s", err, st, truncate(string(raw)))
		return
	}
	s0 := time.Now()
	if out, err := kubectl(ctx, e.kubeconfig, "-n", "jazo-auth", "delete", "job", "console-client", "--ignore-not-found", "--wait"); err != nil {
		t.Errorf("console client repair: delete job: %v: %s", err, out)
		return
	}
	if out, err := kubectl(ctx, e.kubeconfig, "-n", "flux-system", "annotate", "kustomization", "keycloak-clients", "--overwrite",
		"reconcile.fluxcd.io/requestedAt="+time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Errorf("console client repair: annotate keycloak-clients: %v: %s", err, out)
		return
	}
	var mappers []string
	ok, last := poll(ctx, consoleRepairWait, 10*time.Second, func() (bool, string) {
		tok, err := adminToken()
		if err != nil {
			return false, err.Error()
		}
		id, err := clientID(tok)
		if err != nil || id == "" {
			return false, fmt.Sprintf("client not back yet (%v)", err)
		}
		st, raw, err := keycloakAdmin(ctx, e, tok, http.MethodGet, "/admin/realms/jazo/clients/"+id+"/protocol-mappers/models", nil)
		var ms []struct {
			Name           string `json:"name"`
			ProtocolMapper string `json:"protocolMapper"`
		}
		if err != nil || st != http.StatusOK || json.Unmarshal(raw, &ms) != nil {
			return false, fmt.Sprintf("read the mappers: %v, status %d", err, st)
		}
		mappers = mappers[:0]
		for _, m := range ms {
			mappers = append(mappers, m.Name+"="+m.ProtocolMapper)
		}
		slices.Sort(mappers)
		return slices.Equal(mappers, []string{"audience-jazo-api=oidc-audience-mapper", "groups=oidc-group-membership-mapper"}),
			"mappers " + strings.Join(mappers, ",")
	})
	if !ok {
		t.Errorf("console client repair: the Job did not recreate %s with its mappers within %s; last: %s", consoleClientID, consoleRepairWait, last)
		return
	}
	t.Logf("console client repair: %s recreated by the Job %s after its deletion (%s)", consoleClientID, time.Since(s0).Round(time.Second), strings.Join(mappers, ", "))
}

// apiRequest sends one request to the console with an optional bearer token
// and returns the status and body.
func apiRequest(ctx context.Context, hc *http.Client, method, u, token string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return 0, "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<18))
	return resp.StatusCode, string(b), err
}

// apiReads (c5) checks the first resource routes of jazo-api with the real
// token of a member of tenants/default/default.admins: its identity, the list
// of tenants filtered to its own, a tenant outside its scope (404, never 403),
// the catalogue, a write it may not do (403), and that the same calls without
// a token are refused (401).
func apiReads(t *testing.T, e *productEnv) {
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
	adm, err := keycloakAdminToken(ctx, e, kcUser, ce.kcPassword)
	if err != nil {
		t.Fatal(errors.New(redact(err.Error(), ce.kcPassword)))
	}
	suffix := make([]byte, 4)
	secret := make([]byte, 24)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	name := "e2e-reads-" + hex.EncodeToString(suffix)
	password := hex.EncodeToString(secret) + "Aa1!"
	uid, err := createRealmUserIn(ctx, e, adm, name, name+"@example.org", password, tenantAdminGroup("default"))
	if uid != "" {
		defer func() {
			// The admin token lives 60 s: take a new one for the cleanup.
			tok, err := keycloakAdminToken(context.WithoutCancel(ctx), e, kcUser, ce.kcPassword)
			if err == nil {
				var st int
				var raw []byte
				st, raw, err = keycloakAdmin(context.WithoutCancel(ctx), e, tok, http.MethodDelete, "/admin/realms/jazo/users/"+uid, nil)
				if err == nil && st/100 != 2 {
					err = fmt.Errorf("status %d: %s", st, truncate(string(raw)))
				}
			}
			if err != nil {
				t.Errorf("console user: delete %s from Keycloak: %v", name, err)
			}
		}()
	}
	if err != nil {
		t.Fatalf("console user: %s", redact(err.Error(), password))
	}
	tok, err := consoleToken(ctx, e, name, password)
	if err != nil {
		t.Fatalf("console token of %s: %s", name, redact(err.Error(), password))
	}

	get := func(method, path, token string) (int, string) {
		t.Helper()
		st, body, err := apiRequest(ctx, e.hc, method, base+path, token)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return st, body
	}
	errCode := func(body string) string {
		var b struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal([]byte(body), &b)
		return b.Error.Code
	}

	st, body := get(http.MethodGet, "/api/v1/me", tok)
	var me struct {
		PlatformAdmin bool `json:"platformAdmin"`
		Tenants       []struct{ Name, Role string }
	}
	if st != http.StatusOK || json.Unmarshal([]byte(body), &me) != nil || me.PlatformAdmin ||
		len(me.Tenants) != 1 || me.Tenants[0].Name != "default" || me.Tenants[0].Role != "tenant-admin" {
		t.Errorf("GET /me: want 200, tenant default as tenant-admin, not platform admin; got %d %s", st, truncate(body))
	}

	st, body = get(http.MethodGet, "/api/v1/tenants", tok)
	var list struct {
		Tenants []struct{ Name string } `json:"tenants"`
	}
	if st != http.StatusOK || json.Unmarshal([]byte(body), &list) != nil || len(list.Tenants) != 1 || list.Tenants[0].Name != "default" {
		t.Errorf("GET /tenants: want 200 and exactly the tenant default; got %d %s", st, truncate(body))
	}

	if st, body = get(http.MethodGet, "/api/v1/tenants/chat", tok); st != http.StatusNotFound || errCode(body) != "not_found" {
		t.Errorf("GET /tenants/chat: want 404 not_found (outside the scope, never 403); got %d %s", st, truncate(body))
	}

	if st, body = get(http.MethodGet, "/api/v1/catalog", tok); st != http.StatusOK || !strings.Contains(body, `"qwen2.5-0.5b-instruct"`) {
		t.Errorf("GET /catalog: want 200 with qwen2.5-0.5b-instruct; got %d %s", st, truncate(body))
	}

	if st, body = get(http.MethodPost, "/api/v1/tenants", tok); st != http.StatusForbidden || errCode(body) != "forbidden" {
		t.Errorf("POST /tenants as tenant-admin: want 403 forbidden; got %d %s", st, truncate(body))
	}

	for _, c := range [][2]string{{http.MethodGet, "/api/v1/me"}, {http.MethodGet, "/api/v1/tenants"}, {http.MethodGet, "/api/v1/tenants/chat"},
		{http.MethodGet, "/api/v1/catalog"}, {http.MethodPost, "/api/v1/tenants"}} {
		if st, body = get(c[0], c[1], ""); st != http.StatusUnauthorized || errCode(body) != "unauthenticated" {
			t.Errorf("%s %s without token: want 401 unauthenticated; got %d %s", c[0], c[1], st, truncate(body))
		}
	}
}

// apiSend sends one request to the console or to the gateway with a bearer
// token, an optional JSON body and its own timeout (the creation of a key may
// hold the request for 30 s), and returns the status and body.
func apiSend(ctx context.Context, hc *http.Client, method, u, token, body string, timeout time.Duration) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return 0, "", err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<18))
	return resp.StatusCode, string(b), err
}

// newRealmUser creates a Keycloak user of the realm in group and returns its
// name and password with the function that deletes it (non-nil as soon as the
// user exists, even when joining the group failed).
func newRealmUser(ctx context.Context, e *productEnv, kcUser, prefix, group string) (name, password string, cleanup func() error, err error) {
	ce := &e.chat
	adm, err := keycloakAdminToken(ctx, e, kcUser, ce.kcPassword)
	if err != nil {
		return "", "", nil, errors.New(redact(err.Error(), ce.kcPassword))
	}
	suffix := make([]byte, 4)
	secret := make([]byte, 24)
	if _, err := rand.Read(suffix); err != nil {
		return "", "", nil, err
	}
	if _, err := rand.Read(secret); err != nil {
		return "", "", nil, err
	}
	name = prefix + hex.EncodeToString(suffix)
	password = hex.EncodeToString(secret) + "Aa1!"
	uid, err := createRealmUserIn(ctx, e, adm, name, name+"@example.org", password, group)
	if uid != "" {
		cleanup = func() error {
			// The admin token lives 60 s: take a new one for the cleanup.
			tok, err := keycloakAdminToken(context.WithoutCancel(ctx), e, kcUser, ce.kcPassword)
			if err == nil {
				var st int
				var raw []byte
				st, raw, err = keycloakAdmin(context.WithoutCancel(ctx), e, tok, http.MethodDelete, "/admin/realms/jazo/users/"+uid, nil)
				if err == nil && st/100 != 2 {
					err = fmt.Errorf("status %d: %s", st, truncate(string(raw)))
				}
			}
			if err != nil {
				return fmt.Errorf("console user: delete %s from Keycloak: %v", name, err)
			}
			return nil
		}
	}
	if err != nil {
		return "", "", cleanup, fmt.Errorf("console user: %s", redact(err.Error(), password))
	}
	return name, password, cleanup, nil
}

// realmConsoleUser is newRealmUser followed by the login: it returns the access
// token and the identity token, with the cleanup of the user.
func realmConsoleUser(ctx context.Context, e *productEnv, kcUser, prefix, group string) (s consoleSession, cleanup func() error, err error) {
	name, password, cleanup, err := newRealmUser(ctx, e, kcUser, prefix, group)
	if err != nil {
		return s, cleanup, err
	}
	s, err = consoleLogin(ctx, e, name, password)
	if err != nil {
		return s, cleanup, fmt.Errorf("console token of %s: %s", name, redact(err.Error(), password))
	}
	return s, cleanup, nil
}

// consoleUserTokens is realmConsoleUser for a test: it fails t on an error and
// deletes the user when t ends.
func consoleUserTokens(t *testing.T, e *productEnv, kcUser, prefix, group string) (access, id string) {
	t.Helper()
	s := consoleUserSession(t, e, kcUser, prefix, group)
	return s.access, s.id
}

// consoleUserSession is consoleUserTokens with the Keycloak session of the
// login.
func consoleUserSession(t *testing.T, e *productEnv, kcUser, prefix, group string) consoleSession {
	t.Helper()
	s, cleanup, err := realmConsoleUser(e.ctx, e, kcUser, prefix, group)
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
	return s
}

// consoleUser creates a Keycloak user of the realm in group, for the console,
// and returns its token. The user is deleted when t ends.
func consoleUser(t *testing.T, e *productEnv, kcUser, prefix, group string) string {
	t.Helper()
	access, _ := consoleUserTokens(t, e, kcUser, prefix, group)
	return access
}

// apiKeys (c6) checks the key routes of jazo-api with the real tokens of an
// administrator and of a viewer of tenants/default: the administrator creates
// a key and receives its value (which the operator's Role lets the API read),
// the gateway accepts that value, the list never shows it, a viewer and a
// tenant outside the scope are refused, and once the key is deleted the
// gateway refuses the value.
func apiKeys(t *testing.T, e *productEnv) {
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
	admin := consoleUser(t, e, kcUser, "e2e-keys-adm-", tenantAdminGroup("default"))
	viewer := consoleUser(t, e, kcUser, "e2e-keys-view-", "tenants/default/default.viewers")

	call := func(method, path, token, body string) (int, string) {
		t.Helper()
		st, out, err := apiSend(ctx, e.hc, method, base+path, token, body, time.Minute)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return st, out
	}
	errCode := func(body string) string {
		var b struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal([]byte(body), &b)
		return b.Error.Code
	}

	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	name := "e2e-api-" + hex.EncodeToString(suffix)
	keyPath := "/api/v1/tenants/default/keys"
	created, deleted := false, false
	t.Cleanup(func() {
		if created && !deleted {
			// Best effort, with the CLI: the API token may have expired.
			_, _ = e.jazo(t, time.Minute, "key", "revoke", name, "--tenant", "default")
		}
	})

	// Refusals first: nothing is created.
	if st, body := call(http.MethodPost, keyPath, viewer, `{"name":"`+name+`"}`); st != http.StatusForbidden || errCode(body) != "forbidden" {
		t.Errorf("POST %s as viewer: want 403 forbidden; got %d %s", keyPath, st, truncate(body))
	}
	if st, body := call(http.MethodPost, "/api/v1/tenants/chat/keys", admin, `{"name":"`+name+`"}`); st != http.StatusNotFound || errCode(body) != "not_found" {
		t.Errorf("POST /tenants/chat/keys as administrator of default: want 404 not_found; got %d %s", st, truncate(body))
	}
	if st, body := call(http.MethodPost, keyPath, admin, `{"name":"`+name+`-apikey"}`); st != http.StatusBadRequest || errCode(body) != "invalid_request" {
		t.Errorf("POST %s with a name ending in -apikey: want 400; got %d %s", keyPath, st, truncate(body))
	}
	if st, body := call(http.MethodPost, keyPath, "", `{"name":"`+name+`"}`); st != http.StatusUnauthorized {
		t.Errorf("POST %s without token: want 401; got %d %s", keyPath, st, truncate(body))
	}

	s0 := time.Now()
	st, body := call(http.MethodPost, keyPath, admin, `{"name":"`+name+`"}`)
	var made struct {
		Name       string `json:"name"`
		Value      string `json:"value"`
		Equivalent struct {
			CLI string `json:"cli"`
		} `json:"equivalent"`
	}
	if st == http.StatusCreated {
		created = true
	}
	if st != http.StatusCreated || json.Unmarshal([]byte(body), &made) != nil || made.Name != name || made.Value == "" ||
		!strings.Contains(made.Equivalent.CLI, "jazo key create") {
		t.Fatalf("POST %s: want 201 with name, value and equivalent; got %d %s", keyPath, st, redact(truncate(body), made.Value))
	}
	value := made.Value
	if strings.Contains(made.Equivalent.CLI, value) {
		t.Errorf("the equivalent carries the value of the key")
	}
	t.Logf("key %s created through the API in %s", name, time.Since(s0).Round(100*time.Millisecond))

	// The same name again: 409, and the value of the existing key is not read back.
	if st, body = call(http.MethodPost, keyPath, admin, `{"name":"`+name+`"}`); st != http.StatusConflict || strings.Contains(body, value) {
		t.Errorf("POST %s again: want 409 without the value; got %d %s", keyPath, st, redact(truncate(body), value))
	}

	// The gateway accepts the value.
	if st, body, err = apiSend(ctx, e.hc, http.MethodGet, e.apiURL+"/v1/models", value, "", 30*time.Second); err != nil {
		t.Fatalf("GET /v1/models with the new key: %s", redact(err.Error(), value))
	} else if st != http.StatusOK {
		t.Errorf("GET /v1/models with the new key: want 200; got %d %s", st, redact(truncate(body), value))
	}

	// The list shows the key and never its value.
	for who, tok := range map[string]string{"administrator": admin, "viewer": viewer} {
		st, body = call(http.MethodGet, keyPath, tok, "")
		var list struct {
			Keys []struct{ Name, Phase, CreatedAt string } `json:"keys"`
		}
		found := false
		if json.Unmarshal([]byte(body), &list) == nil {
			for _, k := range list.Keys {
				found = found || k.Name == name
			}
		}
		if st != http.StatusOK || !found || strings.Contains(body, value) {
			t.Errorf("GET %s as %s: want 200 listing %s without its value; got %d %s", keyPath, who, name, st, redact(truncate(body), value))
		}
	}

	// Deletion: viewer refused, administrator revokes, the gateway refuses the value.
	if st, body = call(http.MethodDelete, keyPath+"/"+name, viewer, ""); st != http.StatusForbidden {
		t.Errorf("DELETE %s/%s as viewer: want 403; got %d %s", keyPath, name, st, truncate(body))
	}
	if st, body = call(http.MethodDelete, keyPath+"/"+name, admin, ""); st != http.StatusOK || strings.Contains(body, value) {
		t.Fatalf("DELETE %s/%s: want 200; got %d %s", keyPath, name, st, redact(truncate(body), value))
	}
	deleted = true
	ok, last := poll(ctx, time.Minute, 5*time.Second, func() (bool, string) {
		st, body, err := apiSend(ctx, e.hc, http.MethodGet, e.apiURL+"/v1/models", value, "", 30*time.Second)
		if err != nil {
			return false, redact(err.Error(), value)
		}
		return is4xx(st), fmt.Sprintf("%d %s", st, redact(truncate(body), value))
	})
	if !ok {
		t.Errorf("the deleted key is still accepted by the gateway 1m after DELETE: %s", last)
	} else {
		t.Logf("deleted key refused by the gateway: %s", last)
	}
	// The operator's finalizer removes the object after revoking the key: the
	// list shows it as Deleting until then.
	ok, last = poll(ctx, time.Minute, 3*time.Second, func() (bool, string) {
		st, body, err := apiSend(ctx, e.hc, http.MethodGet, base+keyPath, admin, "", 30*time.Second)
		if err != nil {
			return false, err.Error()
		}
		return st == http.StatusOK && !strings.Contains(body, `"`+name+`"`), fmt.Sprintf("%d %s", st, truncate(body))
	})
	if !ok {
		t.Errorf("GET %s: %s still listed 1m after the deletion: %s", keyPath, name, last)
	}
}

// apiAuditMetrics (c7) checks the audit and usage routes of jazo-api with real
// tokens: the platform administrator reads the journal, the erasure requests
// and the usage summaries; an administrator of tenants/default reads the
// journal of default without end_user and is refused the filter on it; no
// token is 401. The answers must be 200 even when the journal or the metrics
// are empty. A refusal here would mean the NetworkPolicy of Loki or the
// Prometheus address of the API is wrong.
func apiAuditMetrics(t *testing.T, e *productEnv) {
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
	platform := consoleUser(t, e, kcUser, "e2e-audit-pf-", "platform-admins")
	admin := consoleUser(t, e, kcUser, "e2e-audit-adm-", tenantAdminGroup("default"))

	get := func(path, token string) (int, string) {
		t.Helper()
		st, body, err := apiSend(ctx, e.hc, http.MethodGet, base+path, token, "", 30*time.Second)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		return st, body
	}
	keys := func(body string) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		_ = json.Unmarshal([]byte(body), &m)
		return m
	}

	st, body := get("/api/v1/audit?limit=5", platform)
	var list struct {
		Entries []map[string]any `json:"entries"`
	}
	if st != http.StatusOK || json.Unmarshal([]byte(body), &list) != nil || list.Entries == nil {
		t.Errorf("GET /audit?limit=5 as platform administrator: want 200 and a list of entries; got %d %s", st, truncate(body))
	}
	if st, body = get("/api/v1/audit/erasures", platform); st != http.StatusOK || keys(body)["erasures"] == nil {
		t.Errorf("GET /audit/erasures as platform administrator: want 200 and a list; got %d %s", st, truncate(body))
	}
	st, body = get("/api/v1/tenants/default/metrics", platform)
	m := keys(body)
	for _, k := range []string{"costPerHour", "gpuAllocated", "gpuQuota", "tokensPerHour", "tokensUsed", "tokenQuota", "currency"} {
		if _, ok := m[k]; !ok || st != http.StatusOK {
			t.Errorf("GET /tenants/default/metrics: want 200 with key %s; got %d %s", k, st, truncate(body))
			break
		}
	}
	// The e2e configuration does not set cost.currency: the default.
	if string(m["currency"]) != `"EUR"` {
		t.Errorf("GET /tenants/default/metrics: currency %s, want \"EUR\"", m["currency"])
	}
	if st, body = get("/api/v1/metrics/overview", platform); st != http.StatusOK || keys(body)["modelsByPhase"] == nil {
		t.Errorf("GET /metrics/overview as platform administrator: want 200; got %d %s", st, truncate(body))
	}

	// A tenant administrator: its own journal without end_user, never the
	// filter on it, nothing platform-wide.
	if st, body = get("/api/v1/audit?tenant=default&limit=5", admin); st != http.StatusOK || strings.Contains(body, "end_user") {
		t.Errorf("GET /audit?tenant=default as its administrator: want 200 without end_user; got %d %s", st, truncate(body))
	}
	for path, want := range map[string]int{
		"/api/v1/audit?tenant=default&end_user=a": http.StatusForbidden,
		"/api/v1/audit?tenant=chat":               http.StatusNotFound,
		"/api/v1/audit":                           http.StatusBadRequest,
		"/api/v1/audit/erasures":                  http.StatusForbidden,
		"/api/v1/metrics/overview":                http.StatusForbidden,
		"/api/v1/tenants/default/metrics":         http.StatusOK,
		"/api/v1/tenants/chat/metrics":            http.StatusNotFound,
	} {
		if st, body = get(path, admin); st != want {
			t.Errorf("GET %s as administrator of default: want %d; got %d %s", path, want, st, truncate(body))
		}
	}
	for _, path := range []string{"/api/v1/audit?limit=5", "/api/v1/audit/erasures", "/api/v1/tenants/default/metrics", "/api/v1/metrics/overview"} {
		if st, body = get(path, ""); st != http.StatusUnauthorized {
			t.Errorf("GET %s without token: want 401; got %d %s", path, st, truncate(body))
		}
	}
}
