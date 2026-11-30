// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const consoleClientID = "jazo-console"

// consoleOrigin is the Flux variable of the console origin (secrets.Vars).
const consoleOrigin = "${JAZO_CONSOLE_ORIGIN}"

// shellVarRE finds a $NAME shell variable (the Flux ${NAME} of the domain and port stay).
var shellVarRE = regexp.MustCompile(`\$[A-Za-z_]`)

// consoleRealmClient returns the client jazo-console of the realm import.
func consoleRealmClient(t *testing.T) map[string]any {
	t.Helper()
	ri := rendered(t, "platform-core/components/", "KeycloakRealmImport", "jazo")
	for _, c := range list(ri, "spec", "realm", "clients") {
		if str(c, "clientId") == consoleClientID {
			return c
		}
	}
	t.Fatalf("realm jazo: no client %s", consoleClientID)
	return nil
}

// heredocOf returns the body of the heredoc that the shell function fn of
// script prints (fn() { cat <<EOF ... EOF }).
func heredocOf(t *testing.T, script, fn string) string {
	t.Helper()
	i := strings.Index(script, fn+"() {")
	if i < 0 {
		t.Fatalf("Job console-client: no function %s", fn)
	}
	rest := script[i:]
	_, after, ok := strings.Cut(rest, "<<")
	if !ok {
		t.Fatalf("Job console-client: %s has no heredoc", fn)
	}
	_, body, ok := strings.Cut(after, "\n")
	if !ok {
		t.Fatalf("Job console-client: %s heredoc is empty", fn)
	}
	end := strings.Index(body, "\nEOF\n")
	if end < 0 {
		t.Fatalf("Job console-client: %s heredoc is not closed", fn)
	}
	return body[:end]
}

func decodeJSON(t *testing.T, what, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("%s: invalid JSON: %v\n%s", what, err, s)
	}
	return m
}

// consoleView is what the two definitions of jazo-console must agree on.
type consoleView struct {
	flags         map[string]any
	pkce          any
	postLogout    any // attribute post.logout.redirect.uris
	tokenLifespan any // attribute access.token.lifespan (seconds)
	redirectURIs  []string
	webOrigins    []string
	defaultScopes []string
	optionalScope []string
	mappers       map[string]map[string]any // name -> mapper without its generated id
}

var consoleFlags = []string{"publicClient", "standardFlowEnabled", "implicitFlowEnabled", "directAccessGrantsEnabled", "serviceAccountsEnabled"}

func viewOf(client map[string]any, defaults, optionals []string, mappers []map[string]any) consoleView {
	v := consoleView{flags: map[string]any{}, redirectURIs: strs(client, "redirectUris"), webOrigins: strs(client, "webOrigins"),
		defaultScopes: defaults, optionalScope: optionals, mappers: map[string]map[string]any{}}
	for _, f := range consoleFlags {
		v.flags[f], _ = lookup(client, f)
	}
	v.pkce, _ = lookup(client, "attributes", "pkce.code.challenge.method")
	v.postLogout, _ = lookup(client, "attributes", "post.logout.redirect.uris")
	v.tokenLifespan, _ = lookup(client, "attributes", "access.token.lifespan")
	for _, m := range mappers {
		v.mappers[str(m, "name")] = m
	}
	return v
}

// checkConsoleView applies the rules every definition of the console client
// must satisfy on its own.
func checkConsoleView(t *testing.T, side string, client map[string]any, v consoleView) {
	t.Helper()
	want := map[string]any{"publicClient": true, "standardFlowEnabled": true, "implicitFlowEnabled": false,
		"directAccessGrantsEnabled": false, "serviceAccountsEnabled": false}
	if !reflect.DeepEqual(v.flags, want) {
		t.Errorf("%s: client flags %v, want %v", side, v.flags, want)
	}
	if v.pkce != "S256" {
		t.Errorf("%s: pkce.code.challenge.method %v, want S256", side, v.pkce)
	}
	for _, k := range []string{"secret", "clientAuthenticatorType", "registrationAccessToken"} {
		if _, ok := client[k]; ok {
			t.Errorf("%s: the public client has a %s", side, k)
		}
	}
	// D36: the console signs in back to /auth/callback/ exactly and logs out
	// back to / exactly; no wildcard. All three values are built on
	// ${JAZO_CONSOLE_ORIGIN}, the origin as the browser serialises it (no
	// :443 in cloud), since Keycloak compares them as strings with the
	// window.location.origin the console sends; never on :${JAZO_HTTPS_PORT}.
	if want := []string{consoleOrigin}; !slices.Equal(v.webOrigins, want) {
		t.Errorf("%s: webOrigins %v, want exactly %v", side, v.webOrigins, want)
	}
	if want := []string{consoleOrigin + "/auth/callback/"}; !slices.Equal(v.redirectURIs, want) {
		t.Errorf("%s: redirectUris %v, want exactly %v", side, v.redirectURIs, want)
	}
	if want := consoleOrigin + "/"; v.postLogout != want {
		t.Errorf("%s: post.logout.redirect.uris %v, want exactly %q", side, v.postLogout, want)
	}
	for _, u := range append(append(slices.Clone(v.redirectURIs), v.webOrigins...), fmt.Sprint(v.postLogout)) {
		if strings.Contains(u, "JAZO_HTTPS_PORT") || strings.Contains(u, "*") {
			t.Errorf("%s: %q uses the HTTPS port or a wildcard instead of ${JAZO_CONSOLE_ORIGIN}", side, u)
		}
	}
	// D36: a 5-minute access token, renewed in memory by the console.
	if v.tokenLifespan != "300" {
		t.Errorf("%s: access.token.lifespan %v, want \"300\" (a string, as Keycloak attributes are)", side, v.tokenLifespan)
	}
	if len(v.mappers) != 2 {
		t.Errorf("%s: %d protocol mappers, want 2", side, len(v.mappers))
	}
	aud, grp := v.mappers["audience-jazo-api"], v.mappers["groups"]
	if str(aud, "protocolMapper") != "oidc-audience-mapper" || str(aud, "config", "included.custom.audience") != "jazo-api" ||
		str(aud, "config", "access.token.claim") != "true" || str(aud, "config", "id.token.claim") != "false" {
		t.Errorf("%s: mapper audience-jazo-api %v, want oidc-audience-mapper for jazo-api on the access token only", side, aud)
	}
	if str(grp, "protocolMapper") != "oidc-group-membership-mapper" || str(grp, "config", "claim.name") != "groups" ||
		str(grp, "config", "full.path") != "true" || str(grp, "config", "access.token.claim") != "true" {
		t.Errorf("%s: mapper groups %v, want oidc-group-membership-mapper, claim groups, full.path \"true\", on the access token", side, grp)
	}
}

// The realm import only runs on a new install, the Job on an existing one:
// both must give the same public client, whose tokens the API trusts.
func TestConsoleClient_realmImportAndJobAgree(t *testing.T) {
	realm := consoleRealmClient(t)
	realmView := viewOf(realm, strs(realm, "defaultClientScopes"), strs(realm, "optionalClientScopes"), list(realm, "protocolMappers"))
	checkConsoleView(t, "realm import", realm, realmView)

	job := rendered(t, keycloakClientsDir, "Job", "console-client")
	c := list(job, "spec", "template", "spec", "containers")[0]
	script := strings.Join(strs(c, "command"), "\n") + "\n" + strings.Join(strs(c, "args"), "\n")
	env := map[string]string{}
	for _, e := range list(c, "env") {
		env[str(e, "name")] = str(e, "value")
		if strings.Contains(strings.ToUpper(str(e, "name")), "SECRET") {
			t.Errorf("Job console-client: env %s: a public client has no secret", str(e, "name"))
		}
	}
	body := heredocOf(t, script, "client_json")
	body = strings.ReplaceAll(body, "$REDIRECT_URI", env["REDIRECT_URI"])
	// The script derives WEB_ORIGIN from POST_LOGOUT_URI (final slash removed).
	if !strings.Contains(script, `WEB_ORIGIN=$(printf '%s' "$POST_LOGOUT_URI" | sed 's#/$##')`) {
		t.Errorf("Job console-client: WEB_ORIGIN is not derived from POST_LOGOUT_URI")
	}
	if _, ok := env["WEB_ORIGIN"]; ok {
		t.Errorf("Job console-client: WEB_ORIGIN must come from POST_LOGOUT_URI, not from its own env value")
	}
	body = strings.ReplaceAll(body, "$WEB_ORIGIN", strings.TrimSuffix(env["POST_LOGOUT_URI"], "/"))
	body = strings.ReplaceAll(body, "$POST_LOGOUT_URI", env["POST_LOGOUT_URI"])
	if shellVarRE.MatchString(body) {
		t.Errorf("Job console-client: client_json still has a shell variable besides REDIRECT_URI, WEB_ORIGIN and POST_LOGOUT_URI:\n%s", body)
	}
	jobClient := decodeJSON(t, "Job client_json", body)
	if str(jobClient, "clientId") != consoleClientID {
		t.Errorf("Job console-client: clientId %q, want %s", str(jobClient, "clientId"), consoleClientID)
	}
	for _, k := range []string{"name", "protocol", "enabled"} {
		if !reflect.DeepEqual(jobClient[k], realm[k]) {
			t.Errorf("%s: Job %v, realm import %v", k, jobClient[k], realm[k])
		}
	}
	mappers := []map[string]any{
		decodeJSON(t, "Job audience mapper", heredocOf(t, script, "audience_mapper_json")),
		decodeJSON(t, "Job groups mapper", heredocOf(t, script, "groups_mapper_json")),
	}
	jobView := viewOf(jobClient, scriptList(t, script, "DEFAULT_SCOPES"), scriptList(t, script, "OPTIONAL_SCOPES"), mappers)
	checkConsoleView(t, "Job console-client", jobClient, jobView)

	if !slices.Equal(jobView.redirectURIs, realmView.redirectURIs) {
		t.Errorf("redirectUris: Job %v, realm import %v", jobView.redirectURIs, realmView.redirectURIs)
	}
	if !slices.Equal(jobView.webOrigins, realmView.webOrigins) {
		t.Errorf("webOrigins: Job %v, realm import %v", jobView.webOrigins, realmView.webOrigins)
	}
	if !reflect.DeepEqual(jobView.flags, realmView.flags) || jobView.pkce != realmView.pkce {
		t.Errorf("flags or PKCE: Job %v %v, realm import %v %v", jobView.flags, jobView.pkce, realmView.flags, realmView.pkce)
	}
	if jobView.postLogout != realmView.postLogout || jobView.tokenLifespan != realmView.tokenLifespan {
		t.Errorf("post.logout.redirect.uris / access.token.lifespan: Job %v / %v, realm import %v / %v",
			jobView.postLogout, jobView.tokenLifespan, realmView.postLogout, realmView.tokenLifespan)
	}
	if !slices.Equal(jobView.defaultScopes, realmView.defaultScopes) || !slices.Equal(jobView.optionalScope, realmView.optionalScope) {
		t.Errorf("scopes: Job %v / %v, realm import %v / %v", jobView.defaultScopes, jobView.optionalScope, realmView.defaultScopes, realmView.optionalScope)
	}
	if !reflect.DeepEqual(jobView.mappers, realmView.mappers) {
		t.Errorf("protocol mappers: Job %v, realm import %v", jobView.mappers, realmView.mappers)
	}
}
