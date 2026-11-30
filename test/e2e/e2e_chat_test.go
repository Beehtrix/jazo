// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// Chat interface (J2d): Open WebUI behind Keycloak SSO, its single LiteLLM
// connection with the key of the tenant "chat" (ADR 0007) and the read-only
// MCP server jazo-platform of the operator (ADR 0008).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	chatop "jazo.ai/platform/internal/operator/chat"
)

const (
	chatNS = "jazo-chat"
	// chatKeySecret is the copy of the ApiKey tenant-chat/chat exported to
	// jazo-chat (internal/operator/chat, CopyName).
	chatKeySecret = "chat-chat-key"
	// chatTeam is the LiteLLM team of the tenant chat (team id = tenant name).
	chatTeam = "chat"
	// chatModelPrefix is the prefix_id of the single Open WebUI connection.
	chatModelPrefix = "chat."
	// customerHeader carries the end user to LiteLLM; Open WebUI sends it
	// with {{USER_EMAIL}}.
	customerHeader = "x-litellm-customer-id"
	e2eCustomer    = "e2e-chat@jazo.local"
	// The realm user admin (platform-admins), password = Keycloak admin password.
	ssoUser  = "admin"
	ssoEmail = "admin@jazo.local"
	// mcpServiceHost is the Service of the operator's MCP server (chattools.PlatformURL).
	mcpServiceHost = "jazo-platform-mcp.jazo-product.svc"
	mcpToolID      = "server:mcp:jazo-platform"
	// pageChatPromptMax bounds the prompt of the one-line question sent as
	// the web page does: a few dozen tokens, against about 7 000 for the
	// built-in tools of Open WebUI.
	pageChatPromptMax = 500
	// LiteLLM writes its spend logs in batches.
	spendLogWait = 3 * time.Minute
	// A one-page PDF is a handful of embedding calls.
	pdfProcessWait = 4 * time.Minute
	probePodWait   = 3 * time.Minute
	// The chat key is exported a few minutes after the install at most, then
	// Open WebUI restarts (image cached: 1 to 3 min on the runner).
	chatKeyWait     = 5 * time.Minute
	chatRolloutWait = 8 * time.Minute
	stableWait      = 15 * time.Second
	// Flux reconciles keycloak-clients on request, then the Job waits for
	// Keycloak and runs a dozen kcadm.sh JVMs.
	roleRepairWait = 8 * time.Minute
)

// chatEnv is what the chat sub-tests share, set by (c2).
type chatEnv struct {
	chatURL, authURL string
	// chatKey is the exported key of the tenant chat; masterKey reads the
	// LiteLLM spend logs; kcPassword is the password of the realm user admin.
	// None of them is ever logged.
	chatKey, masterKey, kcPassword string
	// owuiToken is the Open WebUI session (JWT) of admin after the SSO login.
	owuiToken string
	// mcpToken is the bearer token of jazo-platform, masked like the others.
	mcpToken string
}

// (c2) the chat interface after the install.
func chatInterface(t *testing.T, e *productEnv) {
	ctx := e.ctx
	ce := &e.chat
	// `jazo install` does not wait for the key of the tenant chat: the
	// operator exports it shortly after, then rolls Open WebUI once more.
	waitChatKeyRollout(t, e)
	logOpenWebUIMeasures(t, e, "after the install")

	// /health on https://chat.<domain> through the gateway.
	if ok, last := poll(ctx, 2*time.Minute, 5*time.Second, func() (bool, string) {
		st, _, err := httpGet(ctx, e.hc, ce.chatURL+"/health", "")
		if err != nil {
			return false, err.Error()
		}
		return st == http.StatusOK, fmt.Sprintf("status %d", st)
	}); !ok {
		t.Fatalf("GET %s/health: no 200 within 2m; last: %s", ce.chatURL, last)
	}
	t.Logf("GET %s/health: 200", ce.chatURL)

	var err error
	if ce.masterKey, err = readSecret(ctx, e, "jazo-gateway", "litellm-secrets", "LITELLM_MASTER_KEY"); err != nil {
		t.Fatal(err)
	}
	if ce.kcPassword, err = readSecret(ctx, e, "jazo-auth", "keycloak-admin", "password"); err != nil {
		t.Fatal(err)
	}
	if ce.chatKey, err = readSecret(ctx, e, chatNS, chatKeySecret, "api-key"); err != nil {
		t.Fatalf("exported key of the tenant chat: %v", err)
	}
	if ce.mcpToken, err = readSecret(ctx, e, "jazo-product", "jazo-platform-mcp", "token"); err != nil {
		t.Fatalf("MCP token of jazo-platform: %v", err)
	}

	exportedKey(t, e)
	ssoAndOpenWebUI(t, e)
	nonAdminUser(t, e)
	chatToolList(t, e)
	mcpNetworkPolicy(t, e)
	logOpenWebUIMeasures(t, e, "after the chat checks")
}

// waitChatKeyRollout waits for the exported key of the tenant chat, for the
// connection Secret that holds it, and for a finished, stable rollout of
// deploy/open-webui whose pod template carries the hash of that Secret: the
// only pod left is then the one with the final connection, and no later
// rollout will kill it during the checks.
func waitChatKeyRollout(t *testing.T, e *productEnv) {
	t.Helper()
	ctx := e.ctx
	s0 := time.Now()
	var key string
	if ok, last := poll(ctx, chatKeyWait, 5*time.Second, func() (bool, string) {
		sec, err := e.kc.Typed.CoreV1().Secrets(chatNS).Get(ctx, chatKeySecret, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		key = strings.TrimSpace(string(sec.Data["api-key"]))
		return key != "", "no api-key"
	}); !ok {
		t.Fatalf("Secret %s/%s (key of the tenant chat) not exported within %s after the install; last: %s", chatNS, chatKeySecret, chatKeyWait, last)
	}
	t.Logf("Secret %s/%s present %s after the install", chatNS, chatKeySecret, time.Since(s0).Round(time.Second))

	// rolledOut reports whether the rollout carrying the chat key is done,
	// with the template hash and the revision it saw.
	rolledOut := func() (bool, string, string, string) {
		conn, err := e.kc.Typed.CoreV1().Secrets(chatNS).Get(ctx, chatop.ConnectionsSecret, metav1.GetOptions{})
		if err != nil {
			return false, "", "", err.Error()
		}
		if !strings.Contains(string(conn.Data[chatop.EnvKeys]), key) {
			return false, "", "", "the connection Secret does not hold the chat key yet"
		}
		want := chatop.Hash(conn.Data)
		dep, err := e.kc.Typed.AppsV1().Deployments(chatNS).Get(ctx, "open-webui", metav1.GetOptions{})
		if err != nil {
			return false, "", "", err.Error()
		}
		got := dep.Spec.Template.Annotations[chatop.HashAnnotation]
		rev := dep.Annotations["deployment.kubernetes.io/revision"]
		st := dep.Status
		desc := fmt.Sprintf("revision %s, template hash matches %v, generation %d/%d, replicas %d updated %d ready %d available %d",
			rev, got == want, st.ObservedGeneration, dep.Generation, st.Replicas, st.UpdatedReplicas, st.ReadyReplicas, st.AvailableReplicas)
		if got != want || st.ObservedGeneration != dep.Generation || st.Replicas != 1 || st.UpdatedReplicas != 1 ||
			st.ReadyReplicas != 1 || st.AvailableReplicas != 1 {
			return false, "", "", desc
		}
		pods, err := e.kc.Typed.CoreV1().Pods(chatNS).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/component=open-webui"})
		if err != nil {
			return false, "", "", err.Error()
		}
		if len(pods.Items) != 1 || pods.Items[0].DeletionTimestamp != nil ||
			pods.Items[0].Annotations[chatop.HashAnnotation] != want {
			return false, "", "", fmt.Sprintf("%s; %d Open WebUI pods, want one, not terminating, with the template hash", desc, len(pods.Items))
		}
		return true, want, rev, desc
	}
	var hash, rev string
	if ok, last := poll(ctx, chatRolloutWait, 5*time.Second, func() (bool, string) {
		ok, h, r, desc := rolledOut()
		hash, rev = h, r
		return ok, desc
	}); !ok {
		t.Fatalf("deploy/%s/open-webui not rolled out with the chat key within %s; last: %s", chatNS, chatRolloutWait, last)
	}
	// Stable: same hash and revision a little later (no rollout pending).
	time.Sleep(stableWait)
	if ok, h, r, desc := rolledOut(); !ok || h != hash || r != rev {
		t.Fatalf("deploy/%s/open-webui not stable %s after its rollout (revision %s -> %s); last: %s", chatNS, stableWait, rev, r, desc)
	}
	t.Logf("Open WebUI rolled out with the chat key (revision %s, stable for %s) %s after the install", rev, stableWait, time.Since(s0).Round(time.Second))
}

// exportedKey calls LiteLLM with the exported key of the tenant chat, as Open
// WebUI does: a chat completion with the customer header, attributed to the
// team chat and to that end user, and an embedding (the RAG of the chat).
func exportedKey(t *testing.T, e *productEnv) {
	ctx, ce := e.ctx, &e.chat
	r, err := chatWith(ctx, e.hc, e.apiURL, ce.chatKey, modelAlias, 32, map[string]string{customerHeader: e2eCustomer})
	if err != nil {
		t.Errorf("chat %s with the exported chat key: %v", modelAlias, err)
		return
	}
	if r.Status != http.StatusOK || strings.TrimSpace(r.Reply) == "" {
		t.Errorf("chat %s with the exported chat key: want 200 and a reply, got %s", modelAlias, redact(r.String(), ce.chatKey))
		return
	}
	t.Logf("chat %s with the exported chat key and %s: %q", modelAlias, customerHeader, r.Reply)
	checkAttribution(t, e, r.ID, e2eCustomer)

	er, err := embed(ctx, e.hc, e.apiURL, ce.chatKey, "embed-default", "Le chat de JAZO indexe les documents.")
	switch {
	case err != nil:
		t.Errorf("embeddings with the exported chat key: %v", err)
	case er.Status != http.StatusOK || er.Dim == 0:
		t.Errorf("embeddings embed-default with the exported chat key: want 200 and a vector, got %s", redact(er.String(), ce.chatKey))
	default:
		t.Logf("embeddings embed-default with the exported chat key: dimension %d", er.Dim)
	}
}

// checkAttribution waits for the LiteLLM spend log of requestID and checks
// that it is charged to the team chat and to endUser.
func checkAttribution(t *testing.T, e *productEnv, requestID, endUser string) {
	t.Helper()
	if requestID == "" {
		t.Errorf("attribution of the call of %s: the answer has no id", endUser)
		return
	}
	var team, user string
	ok, last := poll(e.ctx, spendLogWait, 10*time.Second, func() (bool, string) {
		found, tm, eu, err := spendLog(e.ctx, e, requestID)
		if err != nil {
			return false, err.Error()
		}
		if !found {
			return false, "no spend log yet"
		}
		team, user = tm, eu
		return true, fmt.Sprintf("team_id %q, end_user %q", tm, eu)
	})
	if !ok {
		t.Errorf("LiteLLM spend log of %s not written within %s; last: %s", requestID, spendLogWait, last)
		return
	}
	if team != chatTeam || user != endUser {
		t.Errorf("spend log of %s: want team_id %q and end_user %q, got %s", requestID, chatTeam, endUser, last)
		return
	}
	t.Logf("spend log of %s: %s", requestID, last)
}

// spendLog reads the LiteLLM spend log of requestID (master key).
func spendLog(ctx context.Context, e *productEnv, requestID string) (found bool, team, endUser string, err error) {
	st, raw, err := httpGet(ctx, e.hc, e.apiURL+"/spend/logs?request_id="+url.QueryEscape(requestID), e.chat.masterKey)
	if err != nil {
		return false, "", "", err
	}
	if st != http.StatusOK {
		return false, "", "", fmt.Errorf("GET /spend/logs: status %d: %s", st, truncate(redact(string(raw), e.chat.masterKey)))
	}
	var logs []struct {
		TeamID  string `json:"team_id"`
		EndUser string `json:"end_user"`
	}
	if err := json.Unmarshal(raw, &logs); err != nil {
		return false, "", "", fmt.Errorf("decode /spend/logs: %w", err)
	}
	if len(logs) == 0 {
		return false, "", "", nil
	}
	return true, logs[0].TeamID, logs[0].EndUser, nil
}

// ssoAndOpenWebUI logs admin in through the Keycloak form and uses the
// Open WebUI session: role, model list, chat, MCP tool server, PDF.
func ssoAndOpenWebUI(t *testing.T, e *productEnv) {
	ctx, ce := e.ctx, &e.chat
	checkOIDCRedirect(t, e)
	tok, err := ssoLogin(ctx, t, e, ssoUser, ce.kcPassword)
	if err != nil {
		t.Errorf("SSO login of %s: %s", ssoUser, redact(err.Error(), ce.kcPassword))
		return
	}
	ce.owuiToken = tok
	t.Logf("SSO login of %s through Keycloak: Open WebUI session obtained", ssoUser)
	checkSessionAdmin(t, e)

	// Model list: the chat models of the connection, no embedding model.
	ids, err := owuiModels(ctx, e)
	if err != nil {
		t.Errorf("Open WebUI models: %v", err)
	} else {
		t.Logf("Open WebUI models: %v", ids)
		if !slices.Contains(ids, chatModelPrefix+modelAlias) {
			t.Errorf("Open WebUI does not list %s%s: %v", chatModelPrefix, modelAlias, ids)
		}
		for _, id := range ids {
			if strings.Contains(id, "embed-default") || strings.Contains(id, "bge-m3") {
				t.Errorf("Open WebUI lists the embedding model %s", id)
			}
		}
	}

	// One chat completion through Open WebUI: LiteLLM receives the key of
	// the tenant chat and the e-mail of the user in the customer header.
	payload := map[string]any{
		"model":      chatModelPrefix + modelAlias,
		"messages":   []map[string]string{{"role": "user", "content": "Réponds par un seul mot : bonjour"}},
		"stream":     false,
		"max_tokens": 32,
	}
	st, raw, err := owuiJSON(ctx, e, http.MethodPost, "/api/chat/completions", payload)
	switch {
	case err != nil:
		t.Errorf("Open WebUI chat completion: %v", err)
	case st != http.StatusOK:
		t.Errorf("Open WebUI chat completion: status %d: %s", st, truncate(string(raw)))
	default:
		var out struct {
			ID      string `json:"id"`
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
			t.Errorf("Open WebUI chat completion: no reply (%v): %s", err, truncate(string(raw)))
			break
		}
		t.Logf("Open WebUI chat completion (%s%s): %q", chatModelPrefix, modelAlias, out.Choices[0].Message.Content)
		checkAttribution(t, e, out.ID, ssoEmail)
	}
	pageChatCompletion(t, e, ssoEmail)

	// MCP tool server jazo-platform: listed for the admin, and its tools
	// discovered by Open WebUI through the NetworkPolicy with the operator token.
	st, raw, err = owuiJSON(ctx, e, http.MethodGet, "/api/v1/tools/", nil)
	if err != nil || st != http.StatusOK {
		t.Errorf("Open WebUI tools: %v, status %d: %s", err, st, truncate(string(raw)))
	} else if !strings.Contains(string(raw), `"`+mcpToolID+`"`) {
		t.Errorf("Open WebUI tools do not list %s: %s", mcpToolID, truncate(string(raw)))
	}
	if ok, last := poll(ctx, time.Minute, 10*time.Second, func() (bool, string) {
		st, raw, err := owuiJSON(ctx, e, http.MethodGet, "/api/v1/tools/id/"+url.PathEscape(mcpToolID)+"/specs", nil)
		if err != nil {
			return false, err.Error()
		}
		return st == http.StatusOK && strings.Contains(string(raw), "list_tenants"), fmt.Sprintf("status %d: %s", st, truncate(string(raw)))
	}); !ok {
		t.Errorf("Open WebUI cannot discover the tools of %s within 1m; last: %s", mcpToolID, last)
	} else {
		t.Logf("Open WebUI discovers the tools of %s: %s", mcpToolID, last)
	}

	uploadPDF(t, e)
}

// pageChatCompletion sends, on the current Open WebUI session, a chat
// completion the way the web page does: with a session_id. Open WebUI
// v0.13.3 adds its built-in tools to such a request, and to no other, when
// they are on: some thirty definitions, about 7 000 tokens, more than the
// context of the CPU model, which then refuses the message
// (ContextWindowExceededError). They are off by default
// (DEFAULT_MODEL_METADATA of the HelmRelease). Without a chat_id the reply
// comes in the response.
func pageChatCompletion(t *testing.T, e *productEnv, who string) {
	t.Helper()
	payload := map[string]any{
		"model":      chatModelPrefix + modelAlias,
		"messages":   []map[string]string{{"role": "user", "content": "Réponds par un seul mot : bonjour"}},
		"stream":     false,
		"max_tokens": 32,
		"session_id": "e2e-page",
	}
	st, raw, err := owuiJSON(e.ctx, e, http.MethodPost, "/api/chat/completions", payload)
	if err != nil || st != http.StatusOK {
		t.Errorf("Open WebUI chat completion of %s sent as the web page does (session_id): %v, status %d: %s", who, err, st, truncate(string(raw)))
		return
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		t.Errorf("Open WebUI chat completion of %s sent as the web page does (session_id): no reply (%v): %s", who, err, truncate(string(raw)))
		return
	}
	// A short question: a few dozen tokens. The built-in tools alone are
	// thousands. Without the count, nothing is checked.
	if out.Usage.PromptTokens <= 0 {
		t.Errorf("Open WebUI chat completion of %s sent as the web page does (session_id): no usage.prompt_tokens in the reply: %s", who, truncate(string(raw)))
		return
	}
	if out.Usage.PromptTokens > pageChatPromptMax {
		t.Errorf("Open WebUI chat completion of %s sent as the web page does (session_id): %d prompt tokens, want at most %d (built-in tools added to the message?)",
			who, out.Usage.PromptTokens, pageChatPromptMax)
		return
	}
	t.Logf("Open WebUI chat completion of %s sent as the web page does (session_id): %q, %d prompt tokens", who, out.Choices[0].Message.Content, out.Usage.PromptTokens)
}

// checkOIDCRedirect checks that /oauth/oidc/login sends the browser to the
// Keycloak realm jazo with the client open-webui and its redirect URI.
func checkOIDCRedirect(t *testing.T, e *productEnv) {
	t.Helper()
	ce := &e.chat
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Transport: e.hc.Transport, Jar: jar, Timeout: time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(e.ctx, http.MethodGet, ce.chatURL+"/oauth/oidc/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Errorf("GET /oauth/oidc/login: %v", err)
		return
	}
	_ = resp.Body.Close()
	loc, err := resp.Location()
	if err != nil || resp.StatusCode/100 != 3 {
		t.Errorf("GET /oauth/oidc/login: want a redirect, got status %d (%v)", resp.StatusCode, err)
		return
	}
	auth, _ := url.Parse(ce.authURL)
	q := loc.Query()
	wantRedirect := ce.chatURL + "/oauth/oidc/callback"
	if loc.Host != auth.Host || loc.Path != "/realms/jazo/protocol/openid-connect/auth" ||
		q.Get("client_id") != "open-webui" || q.Get("redirect_uri") != wantRedirect {
		t.Errorf("OIDC redirect: want %s/realms/jazo/protocol/openid-connect/auth with client_id open-webui and redirect_uri %s, got %s://%s%s client_id %q redirect_uri %q",
			ce.authURL, wantRedirect, loc.Scheme, loc.Host, loc.Path, q.Get("client_id"), q.Get("redirect_uri"))
		return
	}
	t.Logf("OIDC redirect to Keycloak: %s://%s%s (client open-webui, scope %q)", loc.Scheme, loc.Host, loc.Path, q.Get("scope"))
}

// kcFormRE finds the opening tags of the forms of a page.
var kcFormRE = regexp.MustCompile(`(?s)<form\b[^>]*>`)
var kcActionRE = regexp.MustCompile(`\baction="([^"]+)"`)

// The GET that leads to the login form of Keycloak has no effect: it is
// retried on a gateway error (502, 503, 504), three attempts at most, each
// with a new cookie jar. A 504 « upstream request timeout » was seen once in
// four local e2e runs on the first form after the install, under load
// (docs/j3c-reste-a-faire.md). No other request of a login is retried.
const (
	loginPageAttempts  = 3
	loginPageRetryWait = 5 * time.Second
)

// getLoginPage GETs u (what names it in messages), following the redirects
// to the login form of Keycloak, and returns the client and the jar of the
// attempt that answered, its response (body closed) and its page. Each
// retried attempt, and the one that ends a retry, is logged with its status
// and duration.
func getLoginPage(ctx context.Context, t testing.TB, transport http.RoundTripper, u, what string, wait time.Duration) (*http.Client, *cookiejar.Jar, *http.Response, []byte, error) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		jar, err := cookiejar.New(nil)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		c := &http.Client{Transport: transport, Jar: jar, Timeout: 2 * time.Minute}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		start := time.Now()
		resp, err := c.Do(req)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("GET %s: %w", what, err)
		}
		page, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		took := time.Since(start).Round(time.Millisecond)
		gateway := resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout
		if !gateway || attempt == loginPageAttempts {
			if attempt > 1 {
				t.Logf("GET %s: attempt %d/%d: status %d in %s at %s", what, attempt, loginPageAttempts, resp.StatusCode, took, resp.Request.URL.Path)
			}
			return c, jar, resp, page, nil
		}
		t.Logf("GET %s: attempt %d/%d: status %d in %s at %s; new attempt with a new cookie jar", what, attempt, loginPageAttempts, resp.StatusCode, took, resp.Request.URL.Path)
		select {
		case <-ctx.Done():
			return nil, nil, nil, nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// ssoLogin logs user in like a browser: Open WebUI login, Keycloak login
// form, callback. It returns the Open WebUI session token (cookie "token").
// Errors never carry the password; the caller redacts it anyway.
func ssoLogin(ctx context.Context, t testing.TB, e *productEnv, user, password string) (string, error) {
	ce := &e.chat
	c, jar, resp, page, err := getLoginPage(ctx, t, e.hc.Transport, ce.chatURL+"/oauth/oidc/login", "/oauth/oidc/login", loginPageRetryWait)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		// Keycloak answers 400 « Invalid parameter: redirect_uri » when the
		// client open-webui does not accept the redirect URI.
		return "", fmt.Errorf("Keycloak login page %s: status %d: %s", resp.Request.URL.Path, resp.StatusCode, pageText(page))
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
		return "", fmt.Errorf("no Keycloak login form at %s://%s%s: %s", resp.Request.URL.Scheme, resp.Request.URL.Host, resp.Request.URL.Path, pageText(page))
	}
	form := url.Values{"username": {user}, "password": {password}, "credentialId": {""}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, action, strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("Keycloak login form action is not a URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = c.Do(req)
	if err != nil {
		return "", fmt.Errorf("POST Keycloak login form: %s", redact(err.Error(), password))
	}
	page, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	final := resp.Request.URL
	chat, _ := url.Parse(ce.chatURL)
	if final.Host != chat.Host || final.Path != "/auth" || final.Query().Get("error") != "" {
		return "", fmt.Errorf("after the Keycloak form: want %s/auth, got status %d at %s://%s%s (error %q): %s",
			ce.chatURL, resp.StatusCode, final.Scheme, final.Host, final.Path, final.Query().Get("error"), pageText(page))
	}
	for _, ck := range jar.Cookies(chat) {
		if ck.Name == "token" && ck.Value != "" {
			return ck.Value, nil
		}
	}
	return "", errors.New("no Open WebUI session cookie « token » after the callback")
}

// pageText returns the title and the Keycloak error text of a page, for a
// failure message (no form values: the page never echoes the password).
func pageText(page []byte) string {
	s := string(page)
	var parts []string
	if m := regexp.MustCompile(`(?s)<title>(.*?)</title>`).FindStringSubmatch(s); m != nil {
		parts = append(parts, "title "+strings.TrimSpace(html.UnescapeString(m[1])))
	}
	if m := regexp.MustCompile(`(?s)id="input-error[^"]*"[^>]*>(.*?)<`).FindStringSubmatch(s); m != nil {
		parts = append(parts, "error "+strings.TrimSpace(html.UnescapeString(m[1])))
	}
	if m := regexp.MustCompile(`(?s)class="[^"]*kc-feedback-text[^"]*"[^>]*>(.*?)<`).FindStringSubmatch(s); m != nil {
		parts = append(parts, "feedback "+strings.TrimSpace(html.UnescapeString(m[1])))
	}
	if len(parts) == 0 {
		return truncate(s)
	}
	return strings.Join(parts, "; ")
}

// checkSessionAdmin checks that the Open WebUI session is admin's, with the
// role admin (Keycloak group platform-admins).
func checkSessionAdmin(t *testing.T, e *productEnv) {
	t.Helper()
	st, raw, err := owuiJSON(e.ctx, e, http.MethodGet, "/api/v1/auths/", nil)
	if err != nil || st != http.StatusOK {
		t.Errorf("Open WebUI session user: %v, status %d: %s", err, st, truncate(string(raw)))
		return
	}
	var u struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		t.Errorf("decode the Open WebUI session user: %v", err)
		return
	}
	if u.Email != ssoEmail || u.Role != "admin" {
		t.Errorf("Open WebUI session user: want %s with the role admin (platform-admins), got %s with %q", ssoEmail, u.Email, u.Role)
		return
	}
	t.Logf("Open WebUI session user: %s, role %s", u.Email, u.Role)
}

// owuiModels returns the ids of the models Open WebUI offers to the session.
func owuiModels(ctx context.Context, e *productEnv) ([]string, error) {
	st, raw, err := owuiJSON(ctx, e, http.MethodGet, "/api/models", nil)
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, fmt.Errorf("status %d: %s", st, truncate(string(raw)))
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// uploadPDF uploads a one-page PDF to Open WebUI and waits for its
// processing: text extraction in the pod, embeddings through LiteLLM with
// the chat key, vectors in pgvector.
func uploadPDF(t *testing.T, e *productEnv) {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="jazo-e2e.pdf"`)
	h.Set("Content-Type", "application/pdf")
	part, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(minimalPDF("JAZO e2e : la plateforme JAZO sert des modeles de langage sur site, sans GPU."))
	_ = mw.Close()
	st, raw, err := owuiDo(ctx, e, http.MethodPost, "/api/v1/files/", &body, mw.FormDataContentType())
	if err != nil || st != http.StatusOK {
		t.Errorf("Open WebUI PDF upload: %v, status %d: %s", err, st, truncate(string(raw)))
		return
	}
	var f struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.ID == "" {
		t.Errorf("Open WebUI PDF upload: no file id (%v): %s", err, truncate(string(raw)))
		return
	}
	s0 := time.Now()
	ok, last := poll(ctx, pdfProcessWait, 5*time.Second, func() (bool, string) {
		st, raw, err := owuiJSON(ctx, e, http.MethodGet, "/api/v1/files/"+f.ID+"/process/status", nil)
		if err != nil {
			return false, err.Error()
		}
		var s struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(raw, &s)
		return st == http.StatusOK && (s.Status == "completed" || s.Status == "failed"), fmt.Sprintf("status %d: %s", st, truncate(string(raw)))
	})
	if !ok || !strings.Contains(last, `"completed"`) {
		_, detail, _ := owuiJSON(ctx, e, http.MethodGet, "/api/v1/files/"+f.ID, nil)
		t.Errorf("Open WebUI PDF processing not completed within %s; last: %s; file: %s", pdfProcessWait, last, truncate(redact(string(detail), ce.chatKey)))
		return
	}
	t.Logf("Open WebUI PDF processed (text, embeddings, pgvector) in %s", time.Since(s0).Round(time.Second))
}

// minimalPDF returns a one-page PDF 1.4 showing text (ASCII, no parenthesis
// or backslash), with a correct cross-reference table.
func minimalPDF(text string) []byte {
	stream := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", text)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objs))
	for i, o := range objs {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// chatToolList checks `jazo chat tool list`: jazo-platform with its token
// « défini », and never the token itself.
func chatToolList(t *testing.T, e *productEnv) {
	t.Helper()
	token := e.chat.mcpToken
	out, err := runOut(e.ctx, time.Minute, e.root, e.bin, "chat", "tool", "list", "--cluster", clusterName)
	logOutput(t, "jazo chat tool list: ", out, token)
	if err != nil {
		t.Errorf("jazo chat tool list: %v", err)
		return
	}
	if strings.Contains(out, token) || strings.Contains(out, "jzmcp-") {
		t.Errorf("jazo chat tool list prints the token of jazo-platform")
	}
	if tok, found := tableCell(out, "jazo-platform", "JETON"); !found || tok != "défini" {
		t.Errorf("jazo chat tool list: want jazo-platform with JETON « défini », got %q (found %v)", tok, found)
	}
}

// probeScript resolves the MCP Service, connects to it, to the MCP port and
// to the probe port of the operator pod (argv[1]), then POSTs to /mcp
// without a token. It prints one line per check, never a token. A refused
// or timed-out connection prints "blocked"; any other failure (DNS, routing)
// prints "error", which no expectation accepts as a block.
const probeScript = `
import errno, socket, sys, urllib.request, urllib.error
def classify(e):
    if isinstance(e, (ConnectionRefusedError, TimeoutError, socket.timeout)):
        return "blocked " + type(e).__name__
    return "error " + type(e).__name__
try:
    print("dns-mcp ok", socket.gethostbyname("` + mcpServiceHost + `"))
except Exception as e:
    print("dns-mcp error", type(e).__name__)
def tcp(h, p):
    s = socket.socket(); s.settimeout(5)
    try:
        s.connect((h, p)); return "open"
    except Exception as e:
        return classify(e)
    finally:
        s.close()
print("mcp-service", tcp("` + mcpServiceHost + `", 8090))
print("mcp-pod", tcp(sys.argv[1], 8090))
print("probes-pod", tcp(sys.argv[1], 8081))
req = urllib.request.Request("http://` + mcpServiceHost + `:8090/mcp", data=b"{}", method="POST", headers={"Content-Type": "application/json"})
try:
    urllib.request.urlopen(req, timeout=8); print("mcp-http 200")
except urllib.error.HTTPError as e:
    print("mcp-http", e.code)
except urllib.error.URLError as e:
    print("mcp-http", classify(e.reason) if isinstance(e.reason, BaseException) else "error URLError")
except Exception as e:
    print("mcp-http", classify(e))
`

// probeLines parses the output of probeScript into check -> result.
func probeLines(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			m[k] = v
		}
	}
	return m
}

// mcpNetworkPolicy checks the NetworkPolicy jazo-platform-mcp: the Open
// WebUI pod reaches the MCP port (401 without a token), a pod of jazo-chat
// without the Open WebUI labels does not, and both reach the probe port.
func mcpNetworkPolicy(t *testing.T, e *productEnv) {
	t.Helper()
	ctx := e.ctx
	podIP, err := kubectl(ctx, e.kubeconfig, "-n", "jazo-product", "get", "pods", "-l", "app.kubernetes.io/name=jazo-operator",
		"-o", "jsonpath={.items[0].status.podIP}")
	if err != nil || podIP == "" {
		t.Errorf("operator pod IP: %v: %q", err, podIP)
		return
	}
	out, err := kubectl(ctx, e.kubeconfig, "-n", chatNS, "exec", "deploy/open-webui", "--", "python3", "-c", probeScript, podIP)
	logOutput(t, "from the Open WebUI pod: ", out)
	if err != nil {
		t.Errorf("exec in the Open WebUI pod: %v", err)
	} else {
		got := probeLines(out)
		for k, want := range map[string]string{"mcp-service": "open", "mcp-pod": "open", "probes-pod": "open", "mcp-http": "401"} {
			if got[k] != want {
				t.Errorf("from the Open WebUI pod: %s = %q, want %q", k, got[k], want)
			}
		}
		if !strings.HasPrefix(got["dns-mcp"], "ok ") {
			t.Errorf("from the Open WebUI pod: %s does not resolve: %q", mcpServiceHost, got["dns-mcp"])
		}
	}

	image, err := kubectl(ctx, e.kubeconfig, "-n", chatNS, "get", "deploy", "open-webui", "-o", "jsonpath={.spec.template.spec.containers[0].image}")
	if err != nil || image == "" {
		t.Errorf("Open WebUI image: %v: %q", err, image)
		return
	}
	// A name of its own per run: a pod left by an interrupted or kept run
	// (E2E_KEEP=1) never makes kubectl run fail with AlreadyExists.
	probe := fmt.Sprintf("e2e-mcp-probe-%d", time.Now().Unix())
	// Same namespace, same image, other labels: only the labels differ.
	if out, err := kubectl(ctx, e.kubeconfig, "-n", chatNS, "run", probe, "--image", image, "--image-pull-policy", "IfNotPresent",
		"--restart", "Never", "--labels", "app.kubernetes.io/name=e2e-mcp-probe", "--command", "--", "python3", "-c", probeScript, podIP); err != nil {
		t.Errorf("kubectl run %s: %v: %s", probe, err, out)
		return
	}
	defer func() {
		if out, err := kubectl(context.Background(), e.kubeconfig, "-n", chatNS, "delete", "pod", probe, "--wait=false"); err != nil {
			t.Logf("delete pod %s: %v: %s", probe, err, out)
		}
	}()
	ok, last := poll(ctx, probePodWait, 5*time.Second, func() (bool, string) {
		phase, err := kubectl(ctx, e.kubeconfig, "-n", chatNS, "get", "pod", probe, "-o", "jsonpath={.status.phase}")
		if err != nil {
			return false, err.Error()
		}
		return phase == "Succeeded" || phase == "Failed", "phase " + phase
	})
	if !ok {
		t.Errorf("pod %s/%s not finished within %s; last: %s", chatNS, probe, probePodWait, last)
		return
	}
	out, err = kubectl(ctx, e.kubeconfig, "-n", chatNS, "logs", probe)
	logOutput(t, "from a pod without the Open WebUI labels: ", out)
	if err != nil {
		t.Errorf("logs of %s: %v", probe, err)
		return
	}
	// The probe resolves the Service and reaches the probe port: only the
	// policy can explain a refused or timed-out MCP port.
	got := probeLines(out)
	if !strings.HasPrefix(got["dns-mcp"], "ok ") {
		t.Errorf("from a pod without the Open WebUI labels: %s does not resolve (%q): the block cannot be told apart from DNS", mcpServiceHost, got["dns-mcp"])
	}
	if got["probes-pod"] != "open" {
		t.Errorf("from a pod without the Open WebUI labels: probes-pod = %q, want open (port 8081 stays open to any pod)", got["probes-pod"])
	}
	for _, k := range []string{"mcp-service", "mcp-pod", "mcp-http"} {
		if !strings.HasPrefix(got[k], "blocked ") {
			t.Errorf("from a pod without the Open WebUI labels: %s = %q, want a refused or timed-out connection (NetworkPolicy jazo-platform-mcp)", k, got[k])
		}
	}
}

// (e2) after the upgrade: the realm import is healthy, the Job of the
// client open-webui still converges, and the SSO login still works.
func chatAfterUpgrade(t *testing.T, e *productEnv) {
	ctx, ce := e.ctx, &e.chat
	if ce.kcPassword == "" {
		t.Skip("(c2) did not read the Keycloak password")
	}
	out, err := kubectl(ctx, e.kubeconfig, "-n", "jazo-auth", "get", "keycloakrealmimport", "jazo", "-o",
		`jsonpath={range .status.conditions[*]}{.type}={.status}{" "}{end}`)
	t.Logf("KeycloakRealmImport jazo-auth/jazo after the upgrade: %s", out)
	if err != nil || !strings.Contains(out, "Done=True") || !strings.Contains(out, "HasErrors=False") {
		t.Errorf("KeycloakRealmImport jazo after the upgrade: want Done=True and HasErrors=False, got %v: %q", err, out)
	}
	if ok, last := poll(ctx, 6*time.Minute, 10*time.Second, func() (bool, string) {
		out, err := kubectl(ctx, e.kubeconfig, "-n", "flux-system", "get", "kustomization", "keycloak-clients", "-o",
			`jsonpath={.status.conditions[?(@.type=="Ready")].status}`)
		if err != nil {
			return false, err.Error()
		}
		return out == "True", "Ready=" + out
	}); !ok {
		t.Errorf("Kustomization keycloak-clients not Ready within 6m after the upgrade; last: %s", last)
	}
	if out, err := kubectl(ctx, e.kubeconfig, "-n", chatNS, "get", "deploy", "open-webui", "-o",
		`jsonpath={.spec.template.metadata.annotations.jazo\.ai/connections-hash}`); err != nil || out == "" {
		t.Errorf("deploy/open-webui lost the annotation jazo.ai/connections-hash after the upgrade: %v: %q", err, out)
	}
	checkOIDCRedirect(t, e)
	tok, err := ssoLogin(ctx, t, e, ssoUser, ce.kcPassword)
	if err != nil {
		t.Errorf("SSO login of %s after the upgrade: %s", ssoUser, redact(err.Error(), ce.kcPassword))
		return
	}
	ce.owuiToken = tok
	t.Logf("SSO login of %s after the upgrade: Open WebUI session obtained", ssoUser)
	checkSessionAdmin(t, e)
	roleRepair(t, e)
	logOpenWebUIMeasures(t, e, "after the upgrade")
}

// roleRepair exercises the repair branch of the Job openwebui-oidc-client,
// that a fresh install never runs (the import already lists the role): the
// realm default roles are taken from admin, as on a realm imported before
// the fix; the SSO login of admin must then fail, and work again once the
// Job, recreated by Flux, has granted the roles back.
func roleRepair(t *testing.T, e *productEnv) {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Errorf("role repair: %v", err)
		return
	}
	adm, err := keycloakAdminToken(ctx, e, kcUser, ce.kcPassword)
	if err != nil {
		t.Errorf("role repair: %s", redact(err.Error(), ce.kcPassword))
		return
	}
	uid, role, err := realmAdminAndDefaultRole(ctx, e, adm)
	if err != nil {
		t.Errorf("role repair: %v", err)
		return
	}
	st, raw, err := keycloakAdmin(ctx, e, adm, http.MethodDelete, "/admin/realms/jazo/users/"+uid+"/role-mappings/realm", []json.RawMessage{role})
	if err != nil || st/100 != 2 {
		t.Errorf("role repair: remove default-roles-jazo from admin: %v, status %d: %s", err, st, truncate(string(raw)))
		return
	}
	if has, err := adminHasOfflineAccess(ctx, e, adm, uid); err != nil || has {
		t.Errorf("role repair: admin still has offline_access after the removal (%v)", err)
		return
	}
	if _, err := ssoLogin(ctx, t, e, ssoUser, ce.kcPassword); err == nil {
		t.Errorf("role repair: the SSO login of admin works without offline_access: the test cannot see the repair")
		return
	}
	t.Log("role repair: default-roles-jazo removed from admin, SSO login refused as expected")

	// A new run of the Job: delete the current one (it may still exist for
	// its TTL), then ask Flux to reconcile keycloak-clients now.
	s0 := time.Now()
	if out, err := kubectl(ctx, e.kubeconfig, "-n", "jazo-auth", "delete", "job", "openwebui-oidc-client", "--ignore-not-found", "--wait"); err != nil {
		t.Errorf("role repair: delete job: %v: %s", err, out)
		return
	}
	if out, err := kubectl(ctx, e.kubeconfig, "-n", "flux-system", "annotate", "kustomization", "keycloak-clients", "--overwrite",
		"reconcile.fluxcd.io/requestedAt="+time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Errorf("role repair: annotate keycloak-clients: %v: %s", err, out)
		return
	}
	ok, last := poll(ctx, roleRepairWait, 10*time.Second, func() (bool, string) {
		has, err := adminHasOfflineAccess(ctx, e, adm, uid)
		if err != nil {
			// The admin token lives 60 s: take a new one.
			if a, terr := keycloakAdminToken(ctx, e, kcUser, ce.kcPassword); terr == nil {
				adm = a
			}
			return false, redact(err.Error(), ce.kcPassword)
		}
		out, _ := kubectl(ctx, e.kubeconfig, "-n", "jazo-auth", "get", "job", "openwebui-oidc-client", "-o",
			"jsonpath={.status.succeeded}/{.status.failed}")
		return has, "offline_access " + fmt.Sprint(has) + ", job succeeded/failed " + out
	})
	if !ok {
		t.Errorf("role repair: the Job did not grant default-roles-jazo back to admin within %s; last: %s", roleRepairWait, last)
		return
	}
	if _, err := ssoLogin(ctx, t, e, ssoUser, ce.kcPassword); err != nil {
		t.Errorf("role repair: SSO login of admin after the repair: %s", redact(err.Error(), ce.kcPassword))
		return
	}
	t.Logf("role repair: the Job granted default-roles-jazo back %s after its deletion, SSO login works", time.Since(s0).Round(time.Second))
}

// keycloakAdminToken returns an access token of the Keycloak administrator
// (realm master, client admin-cli), through the public auth endpoint.
func keycloakAdminToken(ctx context.Context, e *productEnv, user, password string) (string, error) {
	form := url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {user}, "password": {password}}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.chat.authURL+"/realms/master/protocol/openid-connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := e.hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("Keycloak admin token: %s", redact(err.Error(), password))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &out) != nil || out.AccessToken == "" {
		return "", fmt.Errorf("Keycloak admin token: status %d: %s", resp.StatusCode, truncate(redact(string(raw), password)))
	}
	return out.AccessToken, nil
}

// keycloakAdmin calls the Keycloak admin API with token; the answer is redacted.
func keycloakAdmin(ctx context.Context, e *productEnv, token, method, path string, body any) (int, []byte, error) {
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
	req, err := http.NewRequestWithContext(ctx, method, e.chat.authURL+path, r)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s: %s", method, path, redact(err.Error(), token))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, []byte(redact(string(raw), token)), err
}

// realmAdminAndDefaultRole returns the id of the realm user admin and the
// representation of the role default-roles-jazo.
func realmAdminAndDefaultRole(ctx context.Context, e *productEnv, token string) (string, json.RawMessage, error) {
	st, raw, err := keycloakAdmin(ctx, e, token, http.MethodGet, "/admin/realms/jazo/users?username="+ssoUser+"&exact=true", nil)
	if err != nil || st != http.StatusOK {
		return "", nil, fmt.Errorf("user admin: %v, status %d: %s", err, st, truncate(string(raw)))
	}
	var users []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &users); err != nil || len(users) != 1 {
		return "", nil, fmt.Errorf("user admin: %v, %d users: %s", err, len(users), truncate(string(raw)))
	}
	st, role, err := keycloakAdmin(ctx, e, token, http.MethodGet, "/admin/realms/jazo/roles/default-roles-jazo", nil)
	if err != nil || st != http.StatusOK {
		return "", nil, fmt.Errorf("role default-roles-jazo: %v, status %d: %s", err, st, truncate(string(role)))
	}
	return users[0].ID, json.RawMessage(role), nil
}

// adminHasOfflineAccess reports whether the realm user uid has the
// effective realm role offline_access.
func adminHasOfflineAccess(ctx context.Context, e *productEnv, token, uid string) (bool, error) {
	st, raw, err := keycloakAdmin(ctx, e, token, http.MethodGet, "/admin/realms/jazo/users/"+uid+"/role-mappings/realm/composite", nil)
	if err != nil {
		return false, err
	}
	if st != http.StatusOK {
		return false, fmt.Errorf("effective roles of admin: status %d: %s", st, truncate(string(raw)))
	}
	var roles []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &roles); err != nil {
		return false, err
	}
	for _, r := range roles {
		if r.Name == "offline_access" {
			return true, nil
		}
	}
	return false, nil
}

// chatKeyRefusesTenantModel is Review Focus 1: the key of the tenant chat
// (the only one Open WebUI holds) is refused on the models of demo-b, and
// Open WebUI does not offer them.
func chatKeyRefusesTenantModel(t *testing.T, e *productEnv, models ...string) {
	t.Helper()
	ce := &e.chat
	if ce.chatKey == "" {
		t.Errorf("Review Focus 1 not checked: (c2) did not read the chat key")
		return
	}
	for _, m := range models {
		r, err := chatWith(e.ctx, e.hc, e.apiURL, ce.chatKey, m, 16, map[string]string{customerHeader: e2eCustomer})
		switch {
		case err != nil:
			t.Errorf("chat %s with the chat key: %v", m, err)
		case r.Status != http.StatusForbidden || !strings.Contains(r.Body, "key_model_access_denied"):
			t.Errorf("chat %s (model of %s) with the chat key: want 403 key_model_access_denied, got %s", m, tenantB, redact(r.String(), ce.chatKey))
		case strings.Contains(r.Body, ce.chatKey):
			t.Errorf("refusal body of %s contains the chat key", m)
		default:
			t.Logf("chat %s (model of %s) with the chat key: refused, %s", m, tenantB, r)
		}
	}
	if ce.owuiToken == "" {
		return
	}
	ids, err := owuiModels(e.ctx, e)
	if err != nil {
		t.Errorf("Open WebUI models: %v", err)
		return
	}
	for _, id := range ids {
		for _, m := range models {
			if strings.HasSuffix(id, m) {
				t.Errorf("Open WebUI offers %s, a model of %s", id, tenantB)
			}
		}
	}
}

// logOpenWebUIMeasures logs the image pull, the rollouts, the readiness and
// the memory of Open WebUI (and of the operator). Measures only: no failure.
func logOpenWebUIMeasures(t *testing.T, e *productEnv, when string) {
	t.Helper()
	ctx := e.ctx
	evs, err := e.kc.Typed.CoreV1().Events(chatNS).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Logf("measures (%s): events: %v", when, err)
	} else {
		for _, ev := range evs.Items {
			if ev.InvolvedObject.Kind == "Pod" && strings.HasPrefix(ev.InvolvedObject.Name, "open-webui") &&
				(ev.Reason == "Pulled" || ev.Reason == "Pulling") && strings.Contains(ev.Message, "open-webui") {
				t.Logf("measures (%s): %s %s %s: %s", when, ev.LastTimestamp.UTC().Format(time.RFC3339), ev.InvolvedObject.Name, ev.Reason, ev.Message)
			}
		}
	}
	dep, err := e.kc.Typed.AppsV1().Deployments(chatNS).Get(ctx, "open-webui", metav1.GetOptions{})
	if err != nil {
		t.Logf("measures (%s): deploy/open-webui: %v", when, err)
		return
	}
	t.Logf("measures (%s): deploy/open-webui created %s, revision %s (one per rollout)", when,
		dep.CreationTimestamp.UTC().Format(time.RFC3339), dep.Annotations["deployment.kubernetes.io/revision"])
	if rss, err := e.kc.Typed.AppsV1().ReplicaSets(chatNS).List(ctx, metav1.ListOptions{}); err == nil {
		for _, rs := range rss.Items {
			if strings.HasPrefix(rs.Name, "open-webui-") {
				t.Logf("measures (%s): ReplicaSet %s created %s, revision %s", when, rs.Name,
					rs.CreationTimestamp.UTC().Format(time.RFC3339), rs.Annotations["deployment.kubernetes.io/revision"])
			}
		}
	}
	if pods, err := e.kc.Typed.CoreV1().Pods(chatNS).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/component=open-webui"}); err == nil {
		for _, p := range pods.Items {
			restarts := int32(0)
			for _, cs := range p.Status.ContainerStatuses {
				restarts += cs.RestartCount
			}
			for _, c := range p.Status.Conditions {
				if c.Type == "Ready" && c.Status == "True" {
					t.Logf("measures (%s): pod %s created %s, ready %s (%s after its creation, %s after the Deployment), %d restarts", when, p.Name,
						p.CreationTimestamp.UTC().Format(time.RFC3339), c.LastTransitionTime.UTC().Format(time.RFC3339),
						c.LastTransitionTime.Sub(p.CreationTimestamp.Time), c.LastTransitionTime.Sub(dep.CreationTimestamp.Time), restarts)
				}
			}
		}
	}
	var top string
	poll(ctx, 90*time.Second, 15*time.Second, func() (bool, string) {
		out, err := kubectl(ctx, e.kubeconfig, "top", "pod", "-n", chatNS)
		top = out
		return err == nil, out
	})
	logOutput(t, "measures ("+when+"): kubectl top pod -n jazo-chat: ", top)
	logNodeAllocation(t, e, when)
	if out, err := kubectl(ctx, e.kubeconfig, "top", "pod", "-n", "jazo-product"); err == nil {
		logOutput(t, "measures ("+when+"): kubectl top pod -n jazo-product: ", out)
	}
}

// readSecret reads one key of a Secret, trimmed.
func readSecret(ctx context.Context, e *productEnv, ns, name, key string) (string, error) {
	v, err := e.kc.ReadSecretKey(ctx, ns, name, key)
	if err != nil {
		return "", fmt.Errorf("read %s/%s %s: %w", ns, name, key, err)
	}
	s := strings.TrimSpace(string(v))
	if s == "" {
		return "", fmt.Errorf("%s/%s %s is empty", ns, name, key)
	}
	return s, nil
}

// httpGet GETs u with an optional bearer key; the answer is capped at 1 MiB.
func httpGet(ctx context.Context, hc *http.Client, u, key string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, errors.New(redact(err.Error(), key))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, raw, err
}

// owuiJSON calls the Open WebUI API with the session token and a JSON body.
func owuiJSON(ctx context.Context, e *productEnv, method, path string, body any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(b)
	}
	return owuiDo(ctx, e, method, path, r, "application/json")
}

// owuiDo calls the Open WebUI API with the session token; the token never
// appears in an error.
func owuiDo(ctx context.Context, e *productEnv, method, path string, body io.Reader, contentType string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, e.chat.chatURL+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+e.chat.owuiToken)
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := e.hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s: %s", method, path, redact(err.Error(), e.chat.owuiToken))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, []byte(redact(string(raw), e.chat.owuiToken, e.chat.chatKey, e.chat.masterKey, e.chat.mcpToken)), err
}

// truncate shortens s for a log line.
func truncate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}

// logNodeAllocation logs the requests and limits allocated on the node
// (kubectl describe node, « Allocated resources »): the memory headroom of the
// runner with the chat stack. Measure only.
func logNodeAllocation(t *testing.T, e *productEnv, when string) {
	t.Helper()
	out, err := kubectl(e.ctx, e.kubeconfig, "describe", "nodes")
	if err != nil {
		t.Logf("node allocation (%s): %v", when, err)
		return
	}
	if _, rest, ok := strings.Cut(out, "Allocated resources:"); ok {
		rest, _, _ = strings.Cut(rest, "Events:")
		logOutput(t, "node allocation ("+when+"): ", strings.TrimRight(rest, "\n"))
	}
}
