// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

// The chat interface for an ordinary SSO user (final J2d review, I3): a realm
// user outside platform-admins gets the Open WebUI role user, the chat
// models, no jazo-platform tool server, and its completions are attributed
// to its e-mail in LiteLLM.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// defaultTenantGroup is the Keycloak group of the tenant default
// (internal/operator/tenant.GroupPath): an ordinary member of a tenant.
const defaultTenantGroup = "tenants/default"

// nonAdminUser creates a realm user outside platform-admins (member of the
// group of the tenant default, random password never logged) through the
// Keycloak admin API, logs it in through the Keycloak form and checks its
// Open WebUI session, then deletes it from Open WebUI and Keycloak.
func nonAdminUser(t *testing.T, e *productEnv) {
	t.Helper()
	ctx, ce := e.ctx, &e.chat
	if ce.owuiToken == "" {
		t.Error("ordinary SSO user: no admin session of Open WebUI (SSO login of admin failed)")
		return
	}
	kcUser, err := readSecret(ctx, e, "jazo-auth", "keycloak-admin", "username")
	if err != nil {
		t.Errorf("ordinary SSO user: %v", err)
		return
	}
	adminToken := func() (string, error) {
		tok, err := keycloakAdminToken(ctx, e, kcUser, ce.kcPassword)
		if err != nil {
			return "", fmt.Errorf("%s", redact(err.Error(), ce.kcPassword))
		}
		return tok, nil
	}
	adm, err := adminToken()
	if err != nil {
		t.Errorf("ordinary SSO user: %v", err)
		return
	}

	suffix := make([]byte, 4)
	secret := make([]byte, 24)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	name := "e2e-user-" + hex.EncodeToString(suffix)
	email := name + "@jazo.local"
	password := hex.EncodeToString(secret) + "Aa1!"

	uid, err := createRealmUser(ctx, e, adm, name, email, password)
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
				t.Errorf("ordinary SSO user: delete %s from Keycloak: %v", name, err)
				return
			}
			t.Logf("ordinary SSO user: %s deleted from Keycloak", name)
		}()
	}
	if err != nil {
		t.Errorf("ordinary SSO user: %s", redact(err.Error(), password))
		return
	}
	t.Logf("ordinary SSO user: %s created in the realm jazo (group %s, not in platform-admins)", name, defaultTenantGroup)

	tok, err := ssoLogin(ctx, t, e, name, password)
	if err != nil {
		t.Errorf("SSO login of %s: %s", name, redact(err.Error(), password))
		return
	}
	// owuiJSON uses ce.owuiToken: the user's session for the checks, then
	// back to admin's for the cleanup and the next sub-tests.
	adminSession := ce.owuiToken
	ce.owuiToken = tok
	owuiID := userSessionChecks(t, e, email)
	ce.owuiToken = adminSession
	if owuiID != "" {
		st, raw, err := owuiJSON(context.WithoutCancel(ctx), e, http.MethodDelete, "/api/v1/users/"+url.PathEscape(owuiID), nil)
		if err != nil || st != http.StatusOK {
			t.Logf("ordinary SSO user: delete %s from Open WebUI: %v, status %d: %s", email, err, st, truncate(string(raw)))
		} else {
			t.Logf("ordinary SSO user: %s deleted from Open WebUI", email)
		}
	}
}

// createRealmUser creates the enabled realm user name with email and
// password, adds it to defaultTenantGroup and returns its id (also when
// the group step fails, for the cleanup). Errors never carry the password.
func createRealmUser(ctx context.Context, e *productEnv, token, name, email, password string) (string, error) {
	return createRealmUserIn(ctx, e, token, name, email, password, defaultTenantGroup)
}

// createRealmUserIn is createRealmUser with the group (path without leading
// slash) the user joins.
func createRealmUserIn(ctx context.Context, e *productEnv, token, name, email, password, groupPath string) (string, error) {
	user := map[string]any{
		"username": name, "email": email, "emailVerified": true, "enabled": true,
		"firstName": "E2E", "lastName": "Utilisateur",
		"credentials": []map[string]any{{"type": "password", "value": password, "temporary": false}},
	}
	st, raw, err := keycloakAdmin(ctx, e, token, http.MethodPost, "/admin/realms/jazo/users", user)
	if err != nil || st != http.StatusCreated {
		return "", fmt.Errorf("create the realm user %s: %v, status %d: %s", name, err, st, truncate(redact(string(raw), password)))
	}
	st, raw, err = keycloakAdmin(ctx, e, token, http.MethodGet, "/admin/realms/jazo/users?username="+url.QueryEscape(name)+"&exact=true", nil)
	var users []struct {
		ID string `json:"id"`
	}
	if err != nil || st != http.StatusOK || json.Unmarshal(raw, &users) != nil || len(users) != 1 {
		return "", fmt.Errorf("read the realm user %s: %v, status %d: %s", name, err, st, truncate(string(raw)))
	}
	uid := users[0].ID
	st, raw, err = keycloakAdmin(ctx, e, token, http.MethodGet, "/admin/realms/jazo/group-by-path/"+groupPath, nil)
	var group struct {
		ID string `json:"id"`
	}
	if err != nil || st != http.StatusOK || json.Unmarshal(raw, &group) != nil || group.ID == "" {
		return uid, fmt.Errorf("Keycloak group %s: %v, status %d: %s", groupPath, err, st, truncate(string(raw)))
	}
	st, raw, err = keycloakAdmin(ctx, e, token, http.MethodPut, "/admin/realms/jazo/users/"+uid+"/groups/"+group.ID, nil)
	if err != nil || st/100 != 2 {
		return uid, fmt.Errorf("add %s to %s: %v, status %d: %s", name, groupPath, err, st, truncate(string(raw)))
	}
	return uid, nil
}

// userSessionChecks runs the checks of an ordinary user on the current
// Open WebUI session and returns its Open WebUI id ("" when unknown).
func userSessionChecks(t *testing.T, e *productEnv, email string) string {
	t.Helper()
	ctx := e.ctx
	st, raw, err := owuiJSON(ctx, e, http.MethodGet, "/api/v1/auths/", nil)
	if err != nil || st != http.StatusOK {
		t.Errorf("Open WebUI session of %s: %v, status %d: %s", email, err, st, truncate(string(raw)))
		return ""
	}
	var u struct {
		ID    string `json:"id"`
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		t.Errorf("decode the Open WebUI session of %s: %v", email, err)
		return ""
	}
	if u.Email != email || u.Role != "user" {
		t.Errorf("Open WebUI session: want %s with the role user (OAUTH_ALLOWED_ROLES=*), got %s with %q", email, u.Email, u.Role)
		return u.ID
	}
	t.Logf("Open WebUI session user: %s, role %s", u.Email, u.Role)

	ids, err := owuiModels(ctx, e)
	switch {
	case err != nil:
		t.Errorf("Open WebUI models of %s: %v", email, err)
	case !slices.Contains(ids, chatModelPrefix+modelAlias):
		t.Errorf("Open WebUI does not list %s%s to %s: %v", chatModelPrefix, modelAlias, email, ids)
	default:
		t.Logf("Open WebUI models of %s: %v", email, ids)
	}
	for _, id := range ids {
		if strings.Contains(id, "embed-default") || strings.Contains(id, "bge-m3") {
			t.Errorf("Open WebUI lists the embedding model %s to %s", id, email)
		}
	}

	// jazo-platform is reserved to platform-admins (access_grants empty).
	st, raw, err = owuiJSON(ctx, e, http.MethodGet, "/api/v1/tools/", nil)
	switch {
	case err != nil:
		t.Errorf("Open WebUI tools of %s: %v", email, err)
	case st == http.StatusOK && strings.Contains(string(raw), `"`+mcpToolID+`"`):
		t.Errorf("Open WebUI lists %s to %s, outside platform-admins: %s", mcpToolID, email, truncate(string(raw)))
	case st == http.StatusOK || st == http.StatusUnauthorized || st == http.StatusForbidden:
		t.Logf("Open WebUI tools of %s: status %d, %s not listed", email, st, mcpToolID)
	default:
		t.Errorf("Open WebUI tools of %s: status %d: %s", email, st, truncate(string(raw)))
	}

	payload := map[string]any{
		"model":      chatModelPrefix + modelAlias,
		"messages":   []map[string]string{{"role": "user", "content": "Réponds par un seul mot : bonjour"}},
		"stream":     false,
		"max_tokens": 32,
	}
	st, raw, err = owuiJSON(ctx, e, http.MethodPost, "/api/chat/completions", payload)
	if err != nil || st != http.StatusOK {
		t.Errorf("Open WebUI chat completion of %s: %v, status %d: %s", email, err, st, truncate(string(raw)))
		return u.ID
	}
	var out struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		t.Errorf("Open WebUI chat completion of %s: no reply (%v): %s", email, err, truncate(string(raw)))
		return u.ID
	}
	t.Logf("Open WebUI chat completion of %s (%s%s): %q", email, chatModelPrefix, modelAlias, out.Choices[0].Message.Content)
	checkAttribution(t, e, out.ID, email)
	pageChatCompletion(t, e, email)
	return u.ID
}
