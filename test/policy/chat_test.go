// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	chatNamespace     = "jazo-chat"
	openWebUIClientID = "open-webui"
	openWebUIRedirect = "https://chat.${JAZO_DOMAIN}:${JAZO_HTTPS_PORT}/oauth/oidc/callback"
	// keycloakImage is the Keycloak server image listed in VERSIONS.md (the
	// default image of the vendored Keycloak operator).
	keycloakImage = "quay.io/keycloak/keycloak:26.8.2"
)

// rendered returns the objects of kind named name in the rendered
// kustomization dir, failing unless there is exactly one.
func rendered(t *testing.T, dir, kind, name string) map[string]any {
	t.Helper()
	var out []map[string]any
	for _, obj := range renderKustomization(t, dir) {
		if obj["kind"] == kind && str(obj, "metadata", "name") == name {
			out = append(out, obj)
		}
	}
	if len(out) != 1 {
		t.Fatalf("%s: %d %s %q, want 1", dir, len(out), kind, name)
	}
	return out[0]
}

// The ApiKeys of the operator export their Secret into jazo-chat (Tâche 4):
// the namespace must exist before product-operator, so infra-controllers
// (the first Kustomization of both profiles) applies it.
func TestChat_namespaceInInfraControllers(t *testing.T) {
	rendered(t, "platform-core/infrastructure/controllers/", "Namespace", chatNamespace)
}

func TestChat_openWebUIDatabase(t *testing.T) {
	c := rendered(t, "platform-core/components/data/", "Cluster", "openwebui-db")
	if ns := str(c, "metadata", "namespace"); ns != chatNamespace {
		t.Errorf("openwebui-db: namespace %q, want %s", ns, chatNamespace)
	}
	img := str(c, "spec", "imageName")
	// The "standard" CNPG images ship pgvector (postgresql-17-pgvector); the
	// "minimal" ones do not.
	if !strings.Contains(img, "-standard-") {
		t.Errorf("openwebui-db: image %q is not a CNPG standard image (pgvector)", img)
	}
	if !strings.Contains(versionsDoc(t), img) {
		t.Errorf("openwebui-db: image %q not listed in VERSIONS.md", img)
	}
	sql := strings.Join(strs(c, "spec", "bootstrap", "initdb", "postInitApplicationSQL"), "\n")
	if !strings.Contains(sql, "CREATE EXTENSION IF NOT EXISTS vector") {
		t.Errorf("openwebui-db: postInitApplicationSQL %q does not create the vector extension", sql)
	}
	if db := str(c, "spec", "bootstrap", "initdb", "database"); db != "app" {
		t.Errorf("openwebui-db: initdb database %q, want app", db)
	}
	// Local CI runner: 2 vCPU.
	for res, max := range map[string]string{"cpu": "50m", "memory": "256Mi"} {
		got := str(c, "spec", "resources", "requests", res)
		if got == "" {
			t.Errorf("openwebui-db: no %s request", res)
			continue
		}
		q, limit := resource.MustParse(got), resource.MustParse(max)
		if q.Cmp(limit) > 0 {
			t.Errorf("openwebui-db: %s request %s above %s", res, got, max)
		}
	}
}

// openWebUIClient returns the open-webui client of the realm import.
func openWebUIClient(t *testing.T) (realmImport, client map[string]any) {
	t.Helper()
	ri := rendered(t, "platform-core/components/", "KeycloakRealmImport", "jazo")
	for _, c := range list(ri, "spec", "realm", "clients") {
		if str(c, "clientId") == openWebUIClientID {
			return ri, c
		}
	}
	t.Fatalf("realm jazo: no client %s", openWebUIClientID)
	return nil, nil
}

func TestChat_realmImportHasOpenWebUIClient(t *testing.T) {
	ri, c := openWebUIClient(t)
	if pub, _ := lookup(c, "publicClient"); pub != false {
		t.Errorf("open-webui: publicClient %v, want false (confidential)", pub)
	}
	if v, _ := lookup(c, "standardFlowEnabled"); v != true {
		t.Errorf("open-webui: standardFlowEnabled %v, want true", v)
	}
	if v, _ := lookup(c, "directAccessGrantsEnabled"); v != false {
		t.Errorf("open-webui: directAccessGrantsEnabled %v, want false", v)
	}
	if s := str(c, "secret"); s != "$${OPENWEBUI_CLIENT_SECRET}" {
		t.Errorf("open-webui: secret %q, want the import placeholder $${OPENWEBUI_CLIENT_SECRET}", s)
	}
	if n, k := str(ri, "spec", "placeholders", "OPENWEBUI_CLIENT_SECRET", "secret", "name"), str(ri, "spec", "placeholders", "OPENWEBUI_CLIENT_SECRET", "secret", "key"); n != "openwebui-oidc-client" || k != "client-secret" {
		t.Errorf("placeholder OPENWEBUI_CLIENT_SECRET: secret %s key %s, want openwebui-oidc-client client-secret", n, k)
	}
	if got := strs(c, "redirectUris"); !slices.Equal(got, []string{openWebUIRedirect}) {
		t.Errorf("open-webui: redirectUris %v, want [%s]", got, openWebUIRedirect)
	}
	if !slices.Contains(strs(c, "optionalClientScopes"), "offline_access") {
		t.Errorf("open-webui: optionalClientScopes %v lacks offline_access", strs(c, "optionalClientScopes"))
	}
	for _, s := range []string{"basic", "profile", "email"} {
		if !slices.Contains(strs(c, "defaultClientScopes"), s) {
			t.Errorf("open-webui: defaultClientScopes lacks %s", s)
		}
	}
	var found bool
	for _, m := range list(c, "protocolMappers") {
		if str(m, "protocolMapper") != "oidc-group-membership-mapper" {
			continue
		}
		found = true
		if str(m, "config", "claim.name") != "groups" || str(m, "config", "full.path") != "false" {
			t.Errorf("open-webui: group mapper config %v, want claim groups, short names", m["config"])
		}
	}
	if !found {
		t.Error("open-webui: no Group Membership mapper")
	}
}

const keycloakClientsDir = "platform-core/components/keycloak-clients/"

// The Job runs in a Flux Kustomization of its own that nothing depends on: a
// failing run never blocks platform-apps and what depends on it.
func TestChat_clientJobOutsidePlatformApps(t *testing.T) {
	for _, obj := range renderKustomization(t, "platform-core/components/") {
		if obj["kind"] == "Job" {
			t.Errorf("platform-apps (components/) renders Job %s: move it to %s", str(obj, "metadata", "name"), keycloakClientsDir)
		}
	}
	for _, dir := range profiles {
		ks := fluxKustomizations(t, dir)
		k, ok := ks["keycloak-clients"]
		if !ok {
			t.Errorf("%s: no Kustomization keycloak-clients", dir)
			continue
		}
		if p := str(k, "spec", "path"); p != "./components/keycloak-clients" {
			t.Errorf("%s: keycloak-clients path %q", dir, p)
		}
		for name, obj := range ks {
			for _, d := range list(obj, "spec", "dependsOn") {
				if str(d, "name") == "keycloak-clients" {
					t.Errorf("%s: %s depends on keycloak-clients", dir, name)
				}
			}
		}
	}
}

// clientJSONBody returns the heredoc of client_json in script.
func clientJSONBody(t *testing.T, script string) string {
	t.Helper()
	i := strings.Index(script, "client_json() {")
	if i < 0 {
		t.Fatal("Job: no client_json function")
	}
	rest := script[i:]
	start := strings.Index(rest, "<<EOF\n")
	end := strings.Index(rest, "\nEOF\n")
	if start < 0 || end < start {
		t.Fatal("Job: client_json has no <<EOF heredoc")
	}
	return rest[start:end]
}

// scriptList returns the words of the shell assignment NAME="a b c".
func scriptList(t *testing.T, script, name string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + name + `="([^"]*)"$`).FindStringSubmatch(script)
	if m == nil {
		t.Fatalf("Job: no %s=\"...\" in the script", name)
	}
	return strings.Fields(m[1])
}

// The realm import only runs on a new install: the Job creates or updates
// the client on an existing cluster, with the same settings, and never
// prints a secret.
func TestChat_openWebUIClientJob(t *testing.T) {
	_, client := openWebUIClient(t)
	job := rendered(t, keycloakClientsDir, "Job", "openwebui-oidc-client")
	if ns := str(job, "metadata", "namespace"); ns != "jazo-auth" {
		t.Errorf("Job: namespace %q, want jazo-auth", ns)
	}
	// A Job's pod template is immutable: Flux recreates it when it changes.
	if v := str(job, "metadata", "annotations", "kustomize.toolkit.fluxcd.io/force"); v != "enabled" {
		t.Errorf("Job: annotation kustomize.toolkit.fluxcd.io/force %q, want enabled", v)
	}
	// Self-healing: the finished Job disappears and Flux recreates it, so it
	// reruns (client deleted by hand, rotated secret, failed run).
	if v, _ := lookup(job, "spec", "ttlSecondsAfterFinished"); v == nil || v.(float64) <= 0 || v.(float64) > 600 {
		t.Errorf("Job: ttlSecondsAfterFinished %v, want 1..600", v)
	}
	if v, _ := lookup(job, "spec", "backoffLimit"); v == nil || v.(float64) > 2 {
		t.Errorf("Job: backoffLimit %v, want at most 2", v)
	}
	cs := list(job, "spec", "template", "spec", "containers")
	if len(cs) != 1 {
		t.Fatalf("Job: %d containers, want 1", len(cs))
	}
	c := cs[0]
	if img := str(c, "image"); img != keycloakImage {
		t.Errorf("Job: image %q, want %s", img, keycloakImage)
	}
	if !strings.Contains(versionsDoc(t), keycloakImage) {
		t.Errorf("VERSIONS.md does not list %s", keycloakImage)
	}
	if v, _ := lookup(c, "securityContext", "readOnlyRootFilesystem"); v != true {
		t.Error("Job: root filesystem not read-only")
	}
	script := strings.Join(strs(c, "command"), "\n") + "\n" + strings.Join(strs(c, "args"), "\n")
	for _, bad := range []string{"set -x", "set -o xtrace", "set -v", "xtrace", "--password", "ADMIN_PASSWORD", "$KC_CLI_PASSWORD"} {
		if strings.Contains(script, bad) {
			t.Errorf("Job: script contains %q (a secret on a command line or in the logs)", bad)
		}
	}
	// The client secret appears once, inside the client_json heredoc (sent
	// to kcadm.sh on stdin), and client_json is only ever piped to kcadm.
	body := clientJSONBody(t, script)
	if n := strings.Count(script, "OPENWEBUI_CLIENT_SECRET"); n != 1 || strings.Count(body, `"secret": "$OPENWEBUI_CLIENT_SECRET"`) != 1 {
		t.Errorf("Job: OPENWEBUI_CLIENT_SECRET appears %d times in the script, want once, in the client_json heredoc", n)
	}
	for _, use := range regexp.MustCompile(`client_json[^\n]*`).FindAllString(script, -1) {
		if !strings.HasPrefix(use, "client_json() {") && !strings.HasPrefix(use, "client_json | kc ") {
			t.Errorf("Job: client_json used as %q, want only piped to kc", use)
		}
	}
	// Client scopes enforced by the Job: exactly those of the realm import.
	if got, want := scriptList(t, script, "DEFAULT_SCOPES"), strs(client, "defaultClientScopes"); !slices.Equal(got, want) {
		t.Errorf("Job: DEFAULT_SCOPES %v, realm import defaultClientScopes %v", got, want)
	}
	if got, want := scriptList(t, script, "OPTIONAL_SCOPES"), strs(client, "optionalClientScopes"); !slices.Equal(got, want) {
		t.Errorf("Job: OPTIONAL_SCOPES %v, realm import optionalClientScopes %v", got, want)
	}
	for _, want := range []string{"kcadm.sh", "clientId=open-webui", "oidc-group-membership-mapper", "-client-scopes", "sync_scopes default", "sync_scopes optional"} {
		if !strings.Contains(script, want) {
			t.Errorf("Job: script lacks %q", want)
		}
	}
	// Literal settings of the client in the script match the realm import.
	for _, k := range []string{"clientId", "name", "protocol", "publicClient", "standardFlowEnabled", "directAccessGrantsEnabled"} {
		v, ok := client[k]
		if !ok {
			t.Errorf("open-webui: no %s in the realm import", k)
			continue
		}
		want := fmt.Sprintf("%q: %v", k, v)
		if sv, isStr := v.(string); isStr {
			want = fmt.Sprintf("%q: %q", k, sv)
		}
		if !strings.Contains(script, want) {
			t.Errorf("Job: script lacks %s (realm import)", want)
		}
	}
	for _, m := range list(client, "protocolMappers") {
		for k, v := range m["config"].(map[string]any) {
			if want := fmt.Sprintf("%q: %q", k, v); !strings.Contains(script, want) {
				t.Errorf("Job: script lacks mapper setting %s (realm import)", want)
			}
		}
	}
	env := map[string]map[string]any{}
	for _, e := range list(c, "env") {
		env[str(e, "name")] = e
	}
	for name, ref := range map[string][2]string{
		"OPENWEBUI_CLIENT_SECRET": {"openwebui-oidc-client", "client-secret"},
		"ADMIN_USER":              {"keycloak-admin", "username"},
		"KC_CLI_PASSWORD":         {"keycloak-admin", "password"},
	} {
		e, ok := env[name]
		if !ok {
			t.Errorf("Job: no env %s", name)
			continue
		}
		if n, k := str(e, "valueFrom", "secretKeyRef", "name"), str(e, "valueFrom", "secretKeyRef", "key"); n != ref[0] || k != ref[1] {
			t.Errorf("Job: env %s from %s/%s, want secret %s key %s", name, n, k, ref[0], ref[1])
		}
	}
	if v := str(env["REDIRECT_URI"], "value"); v != openWebUIRedirect {
		t.Errorf("Job: REDIRECT_URI %q, want %s", v, openWebUIRedirect)
	}
	if v, w := str(env["WEB_ORIGIN"], "value"), strs(client, "webOrigins"); len(w) != 1 || v != w[0] {
		t.Errorf("Job: WEB_ORIGIN %q, realm import webOrigins %v", v, w)
	}
}

const (
	chatComponentDir = "platform-core/components/chat/"
	// openWebUIImage is the Open WebUI image pinned by tag and digest
	// (multi-arch index: linux/amd64, linux/arm64).
	openWebUIImage = "ghcr.io/open-webui/open-webui:v0.13.3@sha256:46b59158e6558eeb980bc828e0f1b30238ad24d82ed84d5e5eda1dab2a082f14"
	// connectionsSecret is written by the operator (internal/operator/chat).
	connectionsSecret = "openwebui-connections"
)

// openWebUIEnv returns the extraEnvVars of the Open WebUI HelmRelease by name.
func openWebUIEnv(t *testing.T, hr map[string]any) map[string]map[string]any {
	t.Helper()
	env := map[string]map[string]any{}
	for _, e := range list(hr, "spec", "values", "extraEnvVars") {
		name := str(e, "name")
		if _, dup := env[name]; dup {
			t.Errorf("open-webui: env %s declared twice", name)
		}
		env[name] = e
	}
	return env
}

func TestChat_openWebUIRelease(t *testing.T) {
	hr := rendered(t, chatComponentDir, "HelmRelease", "open-webui")
	if ns := str(hr, "metadata", "namespace"); ns != chatNamespace {
		t.Errorf("open-webui: namespace %q, want %s", ns, chatNamespace)
	}
	if v := str(hr, "spec", "chart", "spec", "version"); v != "18.0.0" {
		t.Errorf("open-webui: chart version %q, want 18.0.0", v)
	}
	if n := str(hr, "spec", "chart", "spec", "sourceRef", "name"); n != "open-webui" {
		t.Errorf("open-webui: chart from HelmRepository %q, want open-webui", n)
	}
	repo := rendered(t, chatComponentDir, "HelmRepository", "open-webui")
	if u := str(repo, "spec", "url"); u != "https://helm.openwebui.com/" || !strings.Contains(versionsDoc(t), u) {
		t.Errorf("HelmRepository open-webui: url %q, want https://helm.openwebui.com/ listed in VERSIONS.md", u)
	}
	img := str(hr, "spec", "values", "image", "repository") + ":" + str(hr, "spec", "values", "image", "tag")
	if img != openWebUIImage {
		t.Errorf("open-webui: image %q, want %s", img, openWebUIImage)
	}
	if !strings.Contains(versionsDoc(t), openWebUIImage) {
		t.Errorf("VERSIONS.md does not list %s", openWebUIImage)
	}
	// Bundled services off: no Ollama, Pipelines, Tika, terminals or Redis.
	for _, path := range [][]string{{"ollama"}, {"pipelines"}, {"tika"}, {"terminals"}, {"websocket", "redis"}} {
		keys := append(append([]string{"spec", "values"}, path...), "enabled")
		if v, _ := lookup(hr, keys...); v != false {
			t.Errorf("open-webui: %s.enabled %v, want false", strings.Join(path, "."), v)
		}
	}
	// No OpenAI default from the chart (api.openai.com, a dummy key).
	for _, k := range []string{"openaiBaseApiUrl", "openaiApiKey"} {
		if v, _ := lookup(hr, "spec", "values", k); v != "" {
			t.Errorf("open-webui: %s %v, want empty", k, v)
		}
	}
	// One pod at a time on the ReadWriteOnce PVC.
	if k := str(hr, "spec", "values", "workload", "kind"); k != "Deployment" {
		t.Errorf("open-webui: workload.kind %q, want Deployment (the operator stamps deployment/open-webui)", k)
	}
	if s := str(hr, "spec", "values", "strategy", "type"); s != "Recreate" {
		t.Errorf("open-webui: strategy %q, want Recreate", s)
	}
	if f := str(hr, "spec", "values", "fullnameOverride"); f != "open-webui" {
		t.Errorf("open-webui: fullnameOverride %q, want open-webui", f)
	}
}

func TestChat_openWebUIConfiguration(t *testing.T) {
	hr := rendered(t, chatComponentDir, "HelmRelease", "open-webui")
	env := openWebUIEnv(t, hr)
	for name, want := range map[string]string{
		"ENABLE_PERSISTENT_CONFIG":      "False",
		"ENABLE_LOGIN_FORM":             "False",
		"OAUTH_MERGE_ACCOUNTS_BY_EMAIL": "False",
		"ENABLE_PASSWORD_AUTH":          "False",
		"ENABLE_SIGNUP":                 "False",
		"OFFLINE_MODE":                  "True",
		"VECTOR_DB":                     "pgvector",
		"RAG_EMBEDDING_ENGINE":          "openai",
		"RAG_EMBEDDING_MODEL":           "embed-default",
		"RAG_OPENAI_API_BASE_URL":       "http://litellm.jazo-gateway.svc:4000/v1",
		"BYPASS_MODEL_ACCESS_CONTROL":   "True",
		"DEFAULT_USER_ROLE":             "user",
		// Exactly the redirect URI registered on the Keycloak client.
		"OPENID_REDIRECT_URI": openWebUIRedirect,
		"WEBUI_URL":           strings.TrimSuffix(openWebUIRedirect, "/oauth/oidc/callback"),
	} {
		if got := str(env[name], "value"); got != want {
			t.Errorf("open-webui: env %s %q, want %q", name, got, want)
		}
	}
	// No built-in tool of Open WebUI by default: the web page would add
	// some thirty tool definitions to every message (about 7 000 tokens,
	// more than the 4 096 of the CPU model). An administrator turns them
	// back on per model in Open WebUI.
	var meta struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	raw := str(env["DEFAULT_MODEL_METADATA"], "value")
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		t.Errorf("open-webui: env DEFAULT_MODEL_METADATA %q is not a JSON object: %v", raw, err)
	} else if v, set := meta.Capabilities["builtin_tools"]; !set || v != false {
		t.Errorf("open-webui: env DEFAULT_MODEL_METADATA %q, want capabilities.builtin_tools false", raw)
	}
	for name, ref := range map[string][2]string{
		"WEBUI_SECRET_KEY": {"openwebui-secret", "WEBUI_SECRET_KEY"},
		"DATABASE_URL":     {"openwebui-db-app", "uri"},
	} {
		if n, k := str(env[name], "valueFrom", "secretKeyRef", "name"), str(env[name], "valueFrom", "secretKeyRef", "key"); n != ref[0] || k != ref[1] {
			t.Errorf("open-webui: env %s from %s/%s, want secret %s key %s", name, n, k, ref[0], ref[1])
		}
	}
	// The connection (keys included) comes from the operator's Secret only:
	// never a key in the values.
	from := list(hr, "spec", "values", "extraEnvFrom")
	if len(from) != 1 || str(from[0], "secretRef", "name") != connectionsSecret {
		t.Errorf("open-webui: extraEnvFrom %v, want secretRef %s", from, connectionsSecret)
	}
	for _, k := range []string{"OPENAI_API_KEY", "OPENAI_API_KEYS", "OPENAI_API_BASE_URLS", "OPENAI_API_CONFIGS", "RAG_OPENAI_API_KEY"} {
		if _, set := env[k]; set {
			t.Errorf("open-webui: env %s set in the HelmRelease; it belongs to Secret %s (env would override it)", k, connectionsSecret)
		}
	}
	walkStrings(hr["spec"], func(s string) {
		if strings.HasPrefix(s, "sk-") {
			t.Errorf("open-webui: a value looks like an API key: %q", s)
		}
	})
	oidc := map[string]string{
		"clientId":                "open-webui",
		"clientExistingSecret":    "openwebui-oidc-client",
		"clientExistingSecretKey": "client-secret",
		"providerUrl":             "http://keycloak-service.jazo-auth.svc:8080/realms/jazo/.well-known/openid-configuration",
	}
	for k, want := range oidc {
		if got := str(hr, "spec", "values", "sso", "oidc", k); got != want {
			t.Errorf("open-webui: sso.oidc.%s %q, want %q", k, got, want)
		}
	}
	if c := str(hr, "spec", "values", "sso", "groupManagement", "groupsClaim"); c != "groups" {
		t.Errorf("open-webui: groups claim %q, want groups (mapper of the client)", c)
	}
	if r := str(hr, "spec", "values", "sso", "roleManagement", "adminRoles"); r != "platform-admins" {
		t.Errorf("open-webui: admin roles %q, want platform-admins", r)
	}
	// Roles from the Keycloak groups claim: platform-admins is admin, every
	// other SSO user may log in as user.
	if v, _ := lookup(hr, "spec", "values", "sso", "enableRoleManagement"); v != true {
		t.Errorf("open-webui: sso.enableRoleManagement %v, want true", v)
	}
	if c := str(hr, "spec", "values", "sso", "roleManagement", "rolesClaim"); c != "groups" {
		t.Errorf("open-webui: roles claim %q, want groups", c)
	}
	if r := str(hr, "spec", "values", "sso", "roleManagement", "allowedRoles"); r != "*" {
		t.Errorf("open-webui: allowed roles %q, want *", r)
	}
	// The local admin created at the first start holds the "first account"
	// slot (otherwise the first SSO user becomes admin); its credentials come
	// from the generated Secret openwebui-admin.
	for _, k := range []string{"WEBUI_ADMIN_EMAIL", "WEBUI_ADMIN_PASSWORD"} {
		if n, key := str(env[k], "valueFrom", "secretKeyRef", "name"), str(env[k], "valueFrom", "secretKeyRef", "key"); n != "openwebui-admin" || key != k {
			t.Errorf("open-webui: env %s from %s/%s, want secret openwebui-admin key %s", k, n, key, k)
		}
	}
}

// Local CI runner: 2 vCPU, already near full.
func TestChat_openWebUIResources(t *testing.T) {
	hr := rendered(t, chatComponentDir, "HelmRelease", "open-webui")
	cpu := str(hr, "spec", "values", "resources", "requests", "cpu")
	if cpu == "" {
		t.Error("open-webui: no CPU request")
	} else if q, ceiling := resource.MustParse(cpu), resource.MustParse("50m"); q.Cmp(ceiling) > 0 {
		t.Errorf("open-webui: CPU request %q, want at most 50m", cpu)
	}
	if l := str(hr, "spec", "values", "resources", "limits", "cpu"); l != "" {
		t.Errorf("open-webui: CPU limit %q, want none", l)
	}
	req := str(hr, "spec", "values", "resources", "requests", "memory")
	lim := str(hr, "spec", "values", "resources", "limits", "memory")
	if req == "" || lim == "" {
		t.Fatalf("open-webui: memory request %q limit %q, want both", req, lim)
	}
	if l, r := resource.MustParse(lim), resource.MustParse(req); l.Cmp(r) <= 0 {
		t.Errorf("open-webui: memory limit %q not above request %q", lim, req)
	}
}

func TestChat_routeAndKustomization(t *testing.T) {
	r := rendered(t, chatComponentDir, "HTTPRoute", "chat")
	if ns := str(r, "metadata", "namespace"); ns != chatNamespace {
		t.Errorf("HTTPRoute chat: namespace %q", ns)
	}
	if h := strs(r, "spec", "hostnames"); !slices.Equal(h, []string{"chat.${JAZO_DOMAIN}"}) {
		t.Errorf("HTTPRoute chat: hostnames %v", h)
	}
	refs := list(r, "spec", "rules")
	if len(refs) != 1 || len(list(refs[0], "backendRefs")) != 1 ||
		str(list(refs[0], "backendRefs")[0], "name") != "open-webui" || fmt.Sprint(list(refs[0], "backendRefs")[0]["port"]) != "80" {
		t.Errorf("HTTPRoute chat: rules %v, want one backend open-webui:80", refs)
	}
	// platform-apps (components/) must not render Open WebUI: it waits for the operator.
	for _, obj := range renderKustomization(t, "platform-core/components/") {
		if obj["kind"] == "HelmRelease" && str(obj, "metadata", "name") == "open-webui" {
			t.Error("platform-apps renders the Open WebUI HelmRelease")
		}
	}
	for _, dir := range profiles {
		k, ok := fluxKustomizations(t, dir)["chat"]
		if !ok {
			t.Errorf("%s: no Kustomization chat", dir)
			continue
		}
		if p := str(k, "spec", "path"); p != "./components/chat" {
			t.Errorf("%s: chat path %q", dir, p)
		}
	}
}

// TestChat_realmAdminHasDefaultRoles: an imported user gets only the roles
// it lists; without default-roles-jazo (offline_access) Keycloak refuses the
// offline_access scope of Open WebUI, and the SSO login of admin fails. The
// Job grants the roles on realms imported before the fix.
func TestChat_realmAdminHasDefaultRoles(t *testing.T) {
	ri, _ := openWebUIClient(t)
	found := false
	for _, u := range list(ri, "spec", "realm", "users") {
		if str(u, "username") != "admin" {
			continue
		}
		found = true
		roles, _ := lookup(u, "realmRoles")
		rs, _ := roles.([]any)
		// Exactly the roles Keycloak gives a user created by hand: no
		// administration role slips in with this fix.
		if len(rs) != 1 || rs[0] != "default-roles-jazo" {
			t.Errorf("realm user admin: realmRoles %v, want exactly [default-roles-jazo]", roles)
		}
	}
	if !found {
		t.Fatal("realm jazo: no user admin")
	}
	job := rendered(t, keycloakClientsDir, "Job", "openwebui-oidc-client")
	args, _ := lookup(list(job, "spec", "template", "spec", "containers")[0], "args")
	script := fmt.Sprint(args)
	if !strings.Contains(script, `add-roles -r "$REALM" --uusername admin --rolename "default-roles-$REALM"`) {
		t.Error("Job openwebui-oidc-client does not grant default-roles-jazo to the realm user admin")
	}
	// The user lookup is an assignment on its own line, so that set -e fails
	// the Job when kcadm fails; a command substitution inside a test
	// ([ -n "$(kc …)" ]) would hide the error and skip the grant silently.
	if !regexp.MustCompile(`(?m)^\s*uid=\$\(kc get users -r "\$REALM" -q username=admin -q exact=true `).MatchString(script) ||
		!strings.Contains(script, `if [ -n "$uid" ]; then`) {
		t.Error(`Job openwebui-oidc-client: want the admin lookup as uid=$(kc get users …) on its own line, then if [ -n "$uid" ]`)
	}
	if regexp.MustCompile(`\[ -n "\$\(kc `).MatchString(script) || !strings.HasPrefix(strings.TrimSpace(script), "[set -eu") {
		t.Error(`Job openwebui-oidc-client: a kcadm call inside [ -n "$(…)" ] escapes set -e, or the script does not start with set -eu`)
	}
}
