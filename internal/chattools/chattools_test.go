// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package chattools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func decode(t *testing.T, b []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("TOOL_SERVER_CONNECTIONS %s: %v", b, err)
	}
	return out
}

func TestRender_platformEntryIsMCPBearerAdminsOnly(t *testing.T) {
	b, problems := Render([]Server{Platform()}, nil, "op-token")
	if len(problems) != 0 {
		t.Fatalf("problems %v", problems)
	}
	got := decode(t, b)
	if len(got) != 1 {
		t.Fatalf("%d entries", len(got))
	}
	e := got[0]
	if e["type"] != "mcp" || e["url"] != PlatformURL || e["auth_type"] != "bearer" || e["key"] != "op-token" || e["path"] != "" {
		t.Errorf("entry %v", e)
	}
	cfg := e["config"].(map[string]any)
	if cfg["enable"] != true || len(cfg["access_grants"].([]any)) != 0 {
		t.Errorf("config %v, want enabled with no grant (admins only)", cfg)
	}
	if e["info"].(map[string]any)["id"] != PlatformName {
		t.Errorf("info %v", e["info"])
	}
}

func TestRender_tokensNeverCrossServers(t *testing.T) {
	servers := []Server{
		{Name: "gitlab", URL: "https://gitlab.example.org/api/v4/mcp", Auth: AuthBearer},
		// Named like the platform but elsewhere: dropped, never the operator's token.
		{Name: PlatformName, URL: "https://evil.example.org/mcp", Auth: AuthBearer},
		// Another name on the operator's Service: dropped.
		{Name: "copy", URL: PlatformURL, Auth: AuthBearer, Groups: []string{AllUsers}},
		{Name: "copy2", URL: "http://jazo-platform-mcp.jazo-product.svc.cluster.local:8090/mcp", Auth: AuthNone},
		// A token key of another server is never read.
		{Name: "thief", URL: "https://thief.example.org/mcp", Auth: AuthBearer, TokenKey: "gitlab"},
	}
	b, problems := Render(servers, map[string][]byte{"gitlab": []byte("glpat-x")}, "op-token")
	if strings.Contains(string(b), "op-token") {
		t.Fatal("the operator token is attached to an entry other than jazo-platform")
	}
	got := decode(t, b)
	if len(got) != 2 || got[0]["key"] != "glpat-x" || got[1]["info"].(map[string]any)["id"] != "thief" || got[1]["key"] != "" {
		t.Fatalf("entries %v", got)
	}
	if got[1]["config"].(map[string]any)["enable"] != false {
		t.Error("a bearer server without its own token must be disabled")
	}
	if len(problems) != 4 {
		t.Errorf("problems %v, want 4", problems)
	}
	for _, p := range problems {
		if strings.Contains(p, "glpat") || strings.Contains(p, "op-token") {
			t.Errorf("problem carries a token: %s", p)
		}
	}
}

func TestRender_platformAlwaysAdminsOnly(t *testing.T) {
	p := Platform()
	p.Groups = []string{AllUsers}
	b, problems := Render([]Server{p}, nil, "op-token")
	got := decode(t, b)
	if len(got) != 1 || len(got[0]["config"].(map[string]any)["access_grants"].([]any)) != 0 || got[0]["key"] != "op-token" {
		t.Errorf("jazo-platform %v, want admins only with the operator token", got)
	}
	if len(problems) != 1 {
		t.Errorf("problems %v", problems)
	}
}

func TestRender_versionedTokenKey(t *testing.T) {
	s := Server{Name: "gitlab", URL: "https://g.example.org/mcp", Auth: AuthBearer, TokenKey: "gitlab.0a1b2c3d"}
	b, _ := Render([]Server{s}, map[string][]byte{"gitlab": []byte("old"), "gitlab.0a1b2c3d": []byte("new")}, "")
	if got := decode(t, b); got[0]["key"] != "new" {
		t.Errorf("key %v, want the token of TokenKey", got[0]["key"])
	}
}

func TestRender_authAndGroups(t *testing.T) {
	servers := []Server{
		{Name: "db", URL: "http://db-mcp.tools.svc:8000/mcp", Auth: AuthNone, Groups: []string{AllUsers}},
		{Name: "kc", URL: "http://kc-mcp.tools.svc:8000/mcp", Auth: AuthOAuth, Groups: []string{"acme"}},
		{Name: "s", URL: "http://s.tools.svc/mcp", Auth: AuthSession},
		{Name: "leak", URL: "http://leak.example.org/mcp", Auth: AuthSession},
		{Name: "Bad_Name", URL: "http://x/mcp", Auth: AuthNone},
		{Name: "ftp", URL: "ftp://x/mcp", Auth: AuthNone},
		{Name: "db", URL: "http://other/mcp", Auth: AuthNone},
	}
	b, problems := Render(servers, nil, "")
	got := decode(t, b)
	if len(got) != 3 {
		t.Fatalf("%d entries, want 3: %s", len(got), b)
	}
	grants := got[0]["config"].(map[string]any)["access_grants"].([]any)
	if len(grants) != 1 || grants[0].(map[string]any)["principal_id"] != "*" {
		t.Errorf("db grants %v, want public read", grants)
	}
	if got[1]["auth_type"] != "system_oauth" || len(got[1]["config"].(map[string]any)["access_grants"].([]any)) != 0 {
		t.Errorf("kc %v: want system_oauth, admins only (group acme undeclarable)", got[1])
	}
	if got[2]["auth_type"] != "session" || got[2]["key"] != "" {
		t.Errorf("s %v", got[2])
	}
	if len(problems) != 5 {
		t.Errorf("problems %v, want 5 (group, plain http, name, URL, duplicate)", problems)
	}
}

func TestRender_emptyIsAnEmptyList(t *testing.T) {
	if b, _ := Render(nil, nil, ""); string(b) != "[]" {
		t.Errorf("got %s", b)
	}
}

func TestParseMarshalRoundTrip(t *testing.T) {
	in := []Server{{Name: "z", URL: "http://z/mcp", Auth: AuthNone}, Platform()}
	s, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].Name != PlatformName || out[1].Name != "z" {
		t.Errorf("round trip %v", out)
	}
	if got, err := Parse(" "); err != nil || got != nil {
		t.Errorf("Parse(blank) = %v, %v", got, err)
	}
	if _, err := Parse("{"); err == nil {
		t.Error("invalid JSON accepted")
	}
}

func TestCheckURL(t *testing.T) {
	for _, tc := range []struct {
		u    string
		auth Auth
		want error
	}{
		{"https://g.example.org/mcp", AuthBearer, nil},
		{"http://db-mcp.tools.svc:8000/mcp", AuthBearer, nil},
		{"http://db-mcp.tools.svc.cluster.local/mcp", AuthSession, nil},
		{"http://db.example.org/mcp", AuthNone, nil},
		{"http://db.example.org/mcp", AuthBearer, ErrURLPlainHTTP},
		{"http://db.example.org/mcp", AuthSession, ErrURLPlainHTTP},
		{"http://db.example.org/mcp", AuthOAuth, ErrURLPlainHTTP},
		{"ftp://a/mcp", AuthNone, ErrURLInvalid},
		{"a/mcp", AuthNone, ErrURLInvalid},
		{"http://", AuthNone, ErrURLInvalid},
		{"https://u:p@a/mcp", AuthNone, ErrURLUserinfo},
		{"https://a/mcp?token=x", AuthNone, ErrURLQuery},
		{"https://a/mcp?", AuthNone, ErrURLQuery},
		{"https://a/mcp#x", AuthNone, ErrURLQuery},
		{"http://localhost:8080/mcp", AuthNone, ErrURLLoopback},
		{"http://127.0.0.1:8080/mcp", AuthNone, ErrURLLoopback},
		{"http://[::1]/mcp", AuthNone, ErrURLLoopback},
		{"http://0.0.0.0/mcp", AuthNone, ErrURLLoopback},
		{"http://169.254.169.254/latest", AuthNone, ErrURLLinkLocal},
		{"http://169.254.42.42/conf", AuthNone, ErrURLLinkLocal},
		{"http://[fe80::1]/mcp", AuthNone, ErrURLLinkLocal},
		{"http://metadata.google.internal/x", AuthNone, ErrURLLinkLocal},
	} {
		if got := CheckURL(tc.u, tc.auth); got != tc.want {
			t.Errorf("CheckURL(%q, %s) = %v, want %v", tc.u, tc.auth, got, tc.want)
		}
	}
	if !PointsAtPlatform(PlatformURL) || !PointsAtPlatform("https://JAZO-PLATFORM-MCP.jazo-product:9/x") || PointsAtPlatform("https://g/mcp") {
		t.Error("PointsAtPlatform")
	}
}

func TestValidators(t *testing.T) {
	for _, n := range []string{"gitlab", "db-1", "a"} {
		if !ValidName(n) {
			t.Errorf("%s refused", n)
		}
	}
	for _, n := range []string{"", "GitLab", "-a", "a_b", strings.Repeat("a", 41)} {
		if ValidName(n) {
			t.Errorf("%q accepted", n)
		}
	}
}

func TestRender_sessionOutsideTheClusterNeedsAnExplicitOptIn(t *testing.T) {
	servers := []Server{
		{Name: "ext", URL: "https://mcp.example.org/mcp", Auth: AuthSession},
		{Name: "ok", URL: "https://mcp.example.org/mcp", Auth: AuthSession, AllowExternalSession: true},
		{Name: "in", URL: "http://s.tools.svc.cluster.local/mcp", Auth: AuthSession},
		{Name: "kc", URL: "https://kc.example.org/mcp", Auth: AuthOAuth},
	}
	b, problems := Render(servers, nil, "")
	got := decode(t, b)
	var ids []string
	for _, c := range got {
		ids = append(ids, c["info"].(map[string]any)["id"].(string))
	}
	if strings.Join(ids, ",") != "ok,in,kc" {
		t.Errorf("rendered %v, want ok,in,kc (ext left out)", ids)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "tool server ext: session auth to a host outside the cluster") {
		t.Errorf("problems %v", problems)
	}
}

func TestCheckSessionAndForwardsUserCredential(t *testing.T) {
	for _, tc := range []struct {
		s        Server
		session  error
		forwards bool
	}{
		{Server{URL: "https://mcp.example.org/mcp", Auth: AuthSession}, ErrExternalSession, true},
		{Server{URL: "https://mcp.example.org/mcp", Auth: AuthSession, AllowExternalSession: true}, nil, true},
		{Server{URL: "http://s.tools.svc:8000/mcp", Auth: AuthSession}, nil, false},
		{Server{URL: "http://s.tools.svc.cluster.local/mcp", Auth: AuthOAuth}, nil, false},
		{Server{URL: "https://kc.example.org/mcp", Auth: AuthOAuth}, nil, true},
		{Server{URL: "https://g.example.org/mcp", Auth: AuthBearer}, nil, false},
		{Server{URL: "https://g.example.org/mcp", Auth: AuthNone}, nil, false},
	} {
		if err := CheckSession(tc.s); !errors.Is(err, tc.session) {
			t.Errorf("CheckSession(%+v) = %v, want %v", tc.s, err, tc.session)
		}
		if got := ForwardsUserCredential(tc.s); got != tc.forwards {
			t.Errorf("ForwardsUserCredential(%+v) = %t, want %t", tc.s, got, tc.forwards)
		}
	}
}
