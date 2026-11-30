// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/internal/chattools"
)

const gitlabToken = "glpat-secret-value-123"

func (h *harness) toolServers() []chattools.Server {
	h.t.Helper()
	s, err := h.c.ToolServers(h.t.Context())
	h.must(err)
	return s
}

func (h *harness) toolTokens() map[string][]byte {
	h.t.Helper()
	var s corev1.Secret
	if err := h.c.C.Get(h.t.Context(), client.ObjectKey{Namespace: chattools.Namespace, Name: chattools.TokensSecret}, &s); err != nil {
		return nil
	}
	return s.Data
}

// tokenOf returns the token stored for the tool server name (its TokenKey).
func (h *harness) tokenOf(name string) (string, bool) {
	h.t.Helper()
	for _, s := range h.toolServers() {
		if s.Name == name {
			v, ok := h.toolTokens()[s.TokenKey]
			return string(v), ok && s.TokenKey != ""
		}
	}
	return "", false
}

// defaultToolServers is the ConfigMap of platform-core (jazo-platform only).
func defaultToolServers(t *testing.T) *corev1.ConfigMap {
	t.Helper()
	data, err := chattools.Marshal([]chattools.Server{chattools.Platform()})
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: chattools.Namespace, Name: chattools.ConfigMap},
		Data:       map[string]string{chattools.ConfigMapKey: data},
	}
}

func TestChatToolAdd_bearerTokenFromEnvironment(t *testing.T) {
	h := newHarness(t, defaultToolServers(t))
	t.Setenv("GITLAB_MCP_TOKEN", gitlabToken+"\n")
	out := h.ok("chat", "tool", "add", "gitlab", "--url", "https://gitlab.example.org/api/v4/mcp",
		"--auth", "bearer", "--token-env", "GITLAB_MCP_TOKEN", "--description", "Tickets GitLab")
	if strings.Contains(out, gitlabToken) {
		t.Fatal("the token is printed")
	}
	want := "Serveur d'outils gitlab déclaré : https://gitlab.example.org/api/v4/mcp, authentification bearer, accès : administrateurs (platform-admins).\n" + rolloutNote + "\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	servers := h.toolServers()
	if len(servers) != 2 || servers[0].Name != "gitlab" || servers[1].Name != chattools.PlatformName {
		t.Fatalf("servers %+v", servers)
	}
	g := servers[0]
	if g.Auth != chattools.AuthBearer || g.Description != "Tickets GitLab" || len(g.Groups) != 1 || g.Groups[0] != chattools.AdminGroup {
		t.Errorf("gitlab %+v", g)
	}
	if got, _ := h.tokenOf("gitlab"); got != gitlabToken {
		t.Errorf("stored token %q", got)
	}
	if !strings.HasPrefix(g.TokenKey, "gitlab.") || len(h.toolTokens()) != 1 {
		t.Errorf("token key %q, tokens %d", g.TokenKey, len(h.toolTokens()))
	}
	var cm corev1.ConfigMap
	h.must(h.c.C.Get(t.Context(), client.ObjectKey{Namespace: chattools.Namespace, Name: chattools.ConfigMap}, &cm))
	if strings.Contains(cm.Data[chattools.ConfigMapKey], gitlabToken) {
		t.Fatal("the token is in the ConfigMap")
	}
}

func TestChatToolAdd_createsTheConfigMapWhenMissing(t *testing.T) {
	h := newHarness(t)
	h.ok("chat", "tool", "add", "db", "--url", "http://db-mcp.tools.svc:8000/mcp", "--groups", "*")
	servers := h.toolServers()
	if len(servers) != 1 || servers[0].Auth != chattools.AuthNone || servers[0].Groups[0] != chattools.AllUsers {
		t.Errorf("servers %+v", servers)
	}
	if h.toolTokens() != nil {
		t.Error("a tokens Secret was created for a server without token")
	}
}

func TestChatToolAdd_refusals(t *testing.T) {
	t.Setenv("EMPTY_TOKEN", "")
	t.Setenv("SOME_TOKEN", "x")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"gitlab", "--url", "https://g/mcp", "--auth", "bearer"}, "Erreur : --auth bearer demande --token-env VARIABLE"},
		{[]string{"gitlab", "--url", "https://g/mcp", "--auth", "bearer", "--token-env", "MISSING_TOKEN_VAR"}, "Erreur : la variable d'environnement MISSING_TOKEN_VAR est absente ou vide\n"},
		{[]string{"gitlab", "--url", "https://g/mcp", "--auth", "bearer", "--token-env", "EMPTY_TOKEN"}, "Erreur : la variable d'environnement EMPTY_TOKEN est absente ou vide\n"},
		{[]string{"gitlab", "--url", "https://g/mcp", "--token-env", "SOME_TOKEN"}, "Erreur : --token-env ne s'utilise qu'avec --auth bearer\n"},
		{[]string{"gitlab", "--url", "https://g/mcp", "--groups", "acme"}, "Erreur : groupe(s) acme non pris en charge"},
		{[]string{"gitlab", "--url", "https://g/mcp", "--groups", "*,platform-admins"}, "Erreur : --groups '*' ouvre le serveur à tous"},
		{[]string{"gitlab", "--url", "ftp://g/mcp"}, "Erreur : URL refusée « ftp://g/mcp » : http ou https"},
		{[]string{"gitlab", "--url", "https://u:p@g/mcp"}, "Erreur : URL refusée « https://u:p@g/mcp » : pas d'identifiants"},
		{[]string{"gitlab", "--url", "https://g/mcp?private_token=x"}, "Erreur : URL refusée « https://g/mcp?private_token=x » : pas de paramètres de requête"},
		{[]string{"gitlab", "--url", "http://localhost:8080/api"}, "Erreur : URL refusée « http://localhost:8080/api » : adresse de bouclage"},
		{[]string{"gitlab", "--url", "http://127.0.0.1:8080/api"}, "Erreur : URL refusée « http://127.0.0.1:8080/api » : adresse de bouclage"},
		{[]string{"gitlab", "--url", "http://169.254.169.254/latest"}, "Erreur : URL refusée « http://169.254.169.254/latest » : adresse lien-local"},
		{[]string{"gitlab", "--url", "http://[fe80::1]/mcp"}, "Erreur : URL refusée « http://[fe80::1]/mcp » : adresse lien-local"},
		{[]string{"gitlab", "--url", "http://g.example.org/mcp", "--auth", "bearer", "--token-env", "SOME_TOKEN"}, "Erreur : URL refusée « http://g.example.org/mcp » : un jeton ne passe en http clair que vers un service du cluster"},
		{[]string{"gitlab", "--url", "http://g.example.org/mcp", "--auth", "session"}, "Erreur : URL refusée « http://g.example.org/mcp » : un jeton ne passe en http clair"},
		{[]string{"copy", "--url", chattools.PlatformURL, "--auth", "bearer", "--groups", "*"}, "Erreur : l'URL " + chattools.PlatformURL + " est celle du serveur de l'opérateur"},
		{[]string{"copy", "--url", "http://jazo-platform-mcp.jazo-product.svc.cluster.local:8090/mcp"}, "Erreur : l'URL http://jazo-platform-mcp.jazo-product.svc.cluster.local:8090/mcp est celle du serveur de l'opérateur"},
		{[]string{"jazo-platform", "--groups", "*"}, "Erreur : jazo-platform est réservé aux administrateurs (platform-admins)"},
		{[]string{"jazo-platform", "--url", "https://evil.example.org/mcp"}, "Erreur : jazo-platform ne se déclare qu'avec son URL"},
		{[]string{"jazo-platform", "--auth", "none"}, "Erreur : jazo-platform utilise le jeton de l'opérateur"},
		{[]string{"GitLab", "--url", "https://g/mcp"}, "Erreur : nom de serveur d'outils invalide « GitLab »"},
		{[]string{"gitlab"}, "Erreur : --url est obligatoire\n"},
		{[]string{"gitlab", "--url", "https://g/mcp", "--auth", "basic"}, "Erreur : authentification inconnue « basic »"},
		{[]string{"jazo-platform", "--token-env", "SOME_TOKEN"}, "Erreur : le jeton de jazo-platform est celui de l'opérateur"},
		{[]string{"ext", "--url", "https://mcp.example.org/mcp", "--auth", "session"}, "Erreur : --auth session refusé vers « https://mcp.example.org/mcp », hors du cluster"},
		{[]string{"ext", "--url", "https://mcp.example.org/mcp", "--auth", "oauth", "--allow-external-session"}, "Erreur : --allow-external-session ne s'utilise qu'avec --auth session\n"},
	} {
		h := newHarness(t, defaultToolServers(t))
		_, errOut := h.fails(append([]string{"chat", "tool", "add"}, tc.args...)...)
		if !strings.HasPrefix(errOut, tc.want) {
			t.Errorf("%v: stderr = %q, want prefix %q", tc.args, errOut, tc.want)
		}
		if len(h.toolServers()) != 1 || h.toolTokens() != nil {
			t.Errorf("%v: refused command changed the declaration", tc.args)
		}
	}
}

func TestChatToolList_neverShowsTokens(t *testing.T) {
	h := newHarness(t, defaultToolServers(t),
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "jazo-product", Name: "jazo-platform-mcp"}, Data: map[string][]byte{"token": []byte("jzmcp-operator-token")}})
	t.Setenv("GITLAB_MCP_TOKEN", gitlabToken)
	h.ok("chat", "tool", "add", "gitlab", "--url", "https://gitlab.example.org/api/v4/mcp", "--auth", "bearer", "--token-env", "GITLAB_MCP_TOKEN")
	h.ok("chat", "tool", "add", "kc", "--url", "http://kc-mcp.tools.svc/mcp", "--auth", "oauth", "--groups", "*")
	// A declaration whose token was lost, one pointing at another server's token.
	servers := h.toolServers()
	gitlabKey := servers[0].TokenKey
	servers = append(servers, chattools.Server{Name: "lost", URL: "https://lost/mcp", Auth: chattools.AuthBearer},
		chattools.Server{Name: "thief", URL: "https://thief/mcp", Auth: chattools.AuthBearer, TokenKey: gitlabKey})
	h.must(h.c.SaveToolServers(t.Context(), servers))

	out := h.ok("chat", "tool", "list")
	for _, secret := range []string{gitlabToken, "jzmcp-operator-token"} {
		if strings.Contains(out, secret) {
			t.Fatalf("list prints a token:\n%s", out)
		}
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	want := [][]string{
		{"NOM", "URL", "AUTH", "JETON", "ACCÈS"},
		{"gitlab", "https://gitlab.example.org/api/v4/mcp", "bearer", "défini", "administrateurs", "(platform-admins)"},
		{"jazo-platform", chattools.PlatformURL, "bearer", "défini", "administrateurs", "(platform-admins)"},
		{"kc", "http://kc-mcp.tools.svc/mcp", "oauth", "-", "tous", "les", "utilisateurs"},
		{"lost", "https://lost/mcp", "bearer", "absent", "administrateurs", "(platform-admins)"},
		{"thief", "https://thief/mcp", "bearer", "absent", "administrateurs", "(platform-admins)"},
	}
	if len(lines) != len(want) {
		t.Fatalf("list:\n%s", out)
	}
	for i, w := range want {
		if got := strings.Fields(lines[i]); strings.Join(got, " ") != strings.Join(w, " ") {
			t.Errorf("line %d = %q, want %q", i, got, w)
		}
	}
}

func TestChatToolList_platformTokenAbsent(t *testing.T) {
	h := newHarness(t, defaultToolServers(t))
	out := h.ok("chat", "tool", "list")
	if !strings.Contains(out, "absent") {
		t.Errorf("list without the operator Secret:\n%s", out)
	}
}

func TestChatToolList_empty(t *testing.T) {
	h := newHarness(t)
	if out := h.ok("chat", "tool", "list"); out != "Aucun serveur d'outils déclaré.\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestChatToolRemove_dropsDeclarationAndToken(t *testing.T) {
	h := newHarness(t, defaultToolServers(t))
	t.Setenv("GITLAB_MCP_TOKEN", gitlabToken)
	h.ok("chat", "tool", "add", "gitlab", "--url", "https://g/mcp", "--auth", "bearer", "--token-env", "GITLAB_MCP_TOKEN")
	out := h.ok("chat", "tool", "remove", "gitlab")
	if out != "Serveur d'outils gitlab retiré.\n"+rolloutNote+"\n" {
		t.Errorf("stdout = %q", out)
	}
	if s := h.toolServers(); len(s) != 1 || s[0].Name != chattools.PlatformName {
		t.Errorf("servers %+v", s)
	}
	if n := len(h.toolTokens()); n != 0 {
		t.Errorf("%d tokens kept", n)
	}
	_, errOut := h.fails("chat", "tool", "remove", "gitlab")
	if errOut != "Erreur : serveur d'outils inconnu : gitlab\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestChatToolAdd_replaceDropsAnUnusedToken(t *testing.T) {
	h := newHarness(t, defaultToolServers(t))
	t.Setenv("GITLAB_MCP_TOKEN", gitlabToken)
	h.ok("chat", "tool", "add", "gitlab", "--url", "https://g/mcp", "--auth", "bearer", "--token-env", "GITLAB_MCP_TOKEN")
	out, errOut, err := h.run("", "chat", "tool", "add", "gitlab", "--url", "https://g/mcp", "--auth", "oauth")
	if err != nil || !strings.HasPrefix(errOut, "Avertissement : https://g/mcp est hors du cluster") {
		t.Fatalf("err = %v, stderr = %q, want the oauth warning", err, errOut)
	}
	if !strings.HasPrefix(out, "Serveur d'outils gitlab remplacé") {
		t.Errorf("stdout = %q", out)
	}
	if n := len(h.toolTokens()); n != 0 {
		t.Errorf("%d tokens kept after switching to oauth", n)
	}
	if s := h.toolServers(); len(s) != 2 {
		t.Errorf("servers %+v", s)
	}
}

func TestChatToolPlatform_removeAndRestore(t *testing.T) {
	h := newHarness(t, defaultToolServers(t))
	out := h.ok("chat", "tool", "remove", chattools.PlatformName)
	if !strings.Contains(out, "Pour le rétablir : jazo chat tool add jazo-platform\n") {
		t.Errorf("stdout = %q", out)
	}
	if len(h.toolServers()) != 0 {
		t.Fatal("jazo-platform not removed")
	}
	h.ok("chat", "tool", "add", chattools.PlatformName)
	s := h.toolServers()
	if len(s) != 1 {
		t.Fatalf("servers %+v", s)
	}
	def := chattools.Platform()
	if s[0].URL != def.URL || s[0].Auth != def.Auth || s[0].Description != def.Description || s[0].Groups[0] != chattools.AdminGroup {
		t.Errorf("restored %+v, want %+v", s[0], def)
	}
	if h.toolTokens() != nil {
		t.Error("a token was stored for jazo-platform")
	}
}

// Review M1: replacing a server with a new URL and token never publishes the
// new token with the old URL (nor the old token with the new URL), and
// changes the rendering once.
func TestChatToolAdd_replaceSwitchesURLAndTokenAtOnce(t *testing.T) {
	h := newHarness(t, defaultToolServers(t))
	t.Setenv("OLD_TOKEN", "glpat-old")
	t.Setenv("NEW_TOKEN", "glpat-new")
	h.ok("chat", "tool", "add", "gitlab", "--url", "https://old.example.org/mcp", "--auth", "bearer", "--token-env", "OLD_TOKEN")

	var renders []string
	h.afterWrite = func() {
		var servers []chattools.Server
		var cm corev1.ConfigMap
		if h.c.C.Get(t.Context(), client.ObjectKey{Namespace: chattools.Namespace, Name: chattools.ConfigMap}, &cm) == nil {
			servers, _ = chattools.Parse(cm.Data[chattools.ConfigMapKey])
		}
		b, _ := chattools.Render(servers, h.toolTokens(), "")
		out := string(b)
		if strings.Contains(out, "old.example.org") && strings.Contains(out, "glpat-new") ||
			strings.Contains(out, "new.example.org") && strings.Contains(out, "glpat-old") {
			t.Errorf("a token is published with the other URL: %s", out)
		}
		if len(renders) == 0 || renders[len(renders)-1] != out {
			renders = append(renders, out)
		}
	}
	renders = nil
	h.afterWrite() // the state before the command
	h.ok("chat", "tool", "add", "gitlab", "--url", "https://new.example.org/mcp", "--auth", "bearer", "--token-env", "NEW_TOKEN")
	if len(renders) != 2 {
		t.Errorf("%d distinct renderings, want 2 (before, after): one Open WebUI restart", len(renders))
	}
	if got, _ := h.tokenOf("gitlab"); got != "glpat-new" || len(h.toolTokens()) != 1 {
		t.Errorf("token %q, %d keys; want only the new one", got, len(h.toolTokens()))
	}
}

func TestChatToolAdd_userCredentialsOutsideTheCluster(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		warning    string
		allowFlag  bool
		noWarnings bool
	}{
		{args: []string{"ext", "--url", "https://mcp.example.org/mcp", "--auth", "session", "--allow-external-session"},
			warning: "Avertissement : https://mcp.example.org/mcp est hors du cluster et recevra le jeton de session Open WebUI", allowFlag: true},
		{args: []string{"kc", "--url", "https://kc.example.org/mcp", "--auth", "oauth"},
			warning: "Avertissement : https://kc.example.org/mcp est hors du cluster et recevra le jeton d'accès Keycloak"},
		{args: []string{"in", "--url", "http://s.tools.svc:8000/mcp", "--auth", "session"}, noWarnings: true},
		{args: []string{"in", "--url", "http://s.tools.svc.cluster.local/mcp", "--auth", "oauth"}, noWarnings: true},
	} {
		h := newHarness(t, defaultToolServers(t))
		out, errOut, err := h.run("", append([]string{"chat", "tool", "add"}, tc.args...)...)
		if err != nil {
			t.Fatalf("%v: err = %v, stderr = %q", tc.args, err, errOut)
		}
		if tc.noWarnings != (errOut == "") || !strings.HasPrefix(errOut, tc.warning) {
			t.Errorf("%v: stderr = %q, want prefix %q", tc.args, errOut, tc.warning)
		}
		if !strings.Contains(out, "Serveur d'outils "+tc.args[0]+" déclaré") {
			t.Errorf("%v: stdout = %q", tc.args, out)
		}
		for _, s := range h.toolServers() {
			if s.Name == tc.args[0] && s.AllowExternalSession != tc.allowFlag {
				t.Errorf("%v: allowExternalSession = %t, want %t", tc.args, s.AllowExternalSession, tc.allowFlag)
			}
		}
	}
}
