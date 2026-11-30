// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/audit"
)

// testWait bounds a check in the tests that expect no network at all.
const testWait = 5 * time.Second

// fastAudit shortens the readings of the journal for the test.
func fastAudit(t *testing.T) {
	t.Helper()
	prev := auditPoll
	auditPoll = 10 * time.Millisecond
	t.Cleanup(func() { auditPoll = prev })
}

// Review focus 1: an address out of reach fails its own check, which names
// the host and what to look at; the others run to their end.
func TestChecks_unreachableEndpointFailsOnlyItsCheck(t *testing.T) {
	p := newPlatform(t)
	p.refuse("chat")
	got := p.run(p.env())
	onlyFailure(t, got, "chat-ui")
	host := "chat.example.com:" + p.port
	want(t, got, "chat-ui", LevelFail, host+" injoignable", "connection refused", "vérifier que "+host)
	for _, name := range []string{"tls", "api-chat", "auth", "grafana", "sso", "console", "audit"} {
		want(t, got, name, LevelOK)
	}
}

func TestChecks_everyAddressUnreachable(t *testing.T) {
	p := newPlatform(t)
	for _, host := range []string{"api", "auth", "grafana", "chat", "console"} {
		p.refuse(host)
	}
	got := p.run(p.env())
	for _, name := range []string{"tls", "api-chat", "auth", "grafana", "sso", "chat-ui", "console"} {
		want(t, got, name, LevelFail, "injoignable")
	}
	want(t, got, "audit", LevelSkip)
	want(t, got, "flux", LevelOK)
}

func TestChecks_missingEndpoints(t *testing.T) {
	p := newPlatform(t)
	p.st.Endpoints = nil
	got := p.run(p.env())
	for _, name := range []string{"tls", "api-chat", "auth", "grafana", "sso"} {
		want(t, got, name, LevelFail, "l'état local ne donne pas l'adresse", "jazo upgrade")
	}
	want(t, got, "chat-ui", LevelSkip)
}

func TestTLS_warnsOnStagingIssuerAndNearExpiry(t *testing.T) {
	t.Run("staging issuer", func(t *testing.T) {
		p := newPlatformCert(t, certOptions{issuer: "(STAGING) Counterfeit Cashew R10"})
		got := p.run(p.env())
		want(t, got, "tls", LevelWarn, "Let's Encrypt staging", "(STAGING) Counterfeit Cashew R10", "tls.issuer", "jazo install --config")
		want(t, got, "api-chat", LevelOK)
	})
	t.Run("near expiry", func(t *testing.T) {
		p := newPlatformCert(t, certOptions{notAfter: time.Now().Add(10*24*time.Hour + time.Hour)})
		want(t, p.run(p.env()), "tls", LevelWarn, "expire dans 10 jour(s)", "cert-manager")
	})
	t.Run("both", func(t *testing.T) {
		p := newPlatformCert(t, certOptions{issuer: "(STAGING) Pretend Pear X1", notAfter: time.Now().Add(36 * time.Hour)})
		want(t, p.run(p.env()), "tls", LevelWarn, "staging", "expire dans 1 jour(s)")
	})
	t.Run("sixteen days is fine", func(t *testing.T) {
		p := newPlatformCert(t, certOptions{notAfter: time.Now().Add(16 * 24 * time.Hour)})
		want(t, p.run(p.env()), "tls", LevelOK, "api.example.com", "JAZO test CA")
	})
}

func TestTLS_failsOnUntrustedCertificate(t *testing.T) {
	p := newPlatform(t)
	env := p.env()
	env.HTTP = p.client(x509.NewCertPool()) // trusts nothing
	got := p.run(env)
	want(t, got, "tls", LevelFail, "certificat de api.example.com:"+p.port+" refusé", "autorité de certification")
	want(t, got, "grafana", LevelFail, "certificat de grafana.example.com")
}

func TestTLS_acceptsAnyStatus(t *testing.T) {
	p := newPlatform(t)
	p.status("api /health/liveliness", http.StatusServiceUnavailable)
	want(t, p.run(p.env()), "tls", LevelOK)
}

func TestAPIChat(t *testing.T) {
	answer := func(p *platform, v map[string]any) {
		p.route("api /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, v) })
	}
	t.Run("sends the expected call", func(t *testing.T) {
		p := newPlatform(t)
		var body map[string]any
		var auth string
		p.route("api /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
			auth = r.Header.Get("Authorization")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			writeJSON(w, http.StatusOK, chatAnswer(testChatID, "Bonjour !", ""))
		})
		env := p.env()
		env.Model = "qwen-chat"
		got := p.run(env)
		want(t, got, "api-chat", LevelOK, "qwen-chat a répondu : « Bonjour ! »")
		if auth != "Bearer "+testKey {
			t.Error("the admin key was not sent as a bearer token")
		}
		if body["model"] != "qwen-chat" || body["max_tokens"] != float64(16) {
			t.Errorf("body = %v, want model qwen-chat and max_tokens 16", body)
		}
	})
	t.Run("answer cut to 60 characters on one line", func(t *testing.T) {
		p := newPlatform(t)
		answer(p, chatAnswer(testChatID, "Bonjour\n"+strings.Repeat("é", 100), ""))
		got := p.run(p.env())
		want(t, got, "api-chat", LevelOK, "« Bonjour "+strings.Repeat("é", 52)+"… »")
		if strings.Contains(got["api-chat"].Detail, strings.Repeat("é", 53)) {
			t.Errorf("answer longer than 60 characters: %s", got["api-chat"].Detail)
		}
	})
	t.Run("reasoning alone passes", func(t *testing.T) {
		p := newPlatform(t)
		answer(p, chatAnswer(testChatID, "", "L'utilisateur demande un bonjour"))
		got := p.run(p.env())
		want(t, got, "api-chat", LevelOK, "raisonnement seul")
		want(t, got, "audit", LevelOK)
		if strings.Contains(got["api-chat"].Detail, "utilisateur demande") {
			t.Error("the reasoning of the model is repeated")
		}
	})
	t.Run("empty answer fails", func(t *testing.T) {
		p := newPlatform(t)
		answer(p, chatAnswer(testChatID, "  ", ""))
		got := p.run(p.env())
		onlyFailure(t, got, "api-chat")
		want(t, got, "api-chat", LevelFail, "sans contenu", "--model")
		want(t, got, "audit", LevelSkip)
	})
	t.Run("unreadable answer fails", func(t *testing.T) {
		p := newPlatform(t)
		p.route("api /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) })
		want(t, p.run(p.env()), "api-chat", LevelFail, "réponse illisible")
	})
	t.Run("unknown model", func(t *testing.T) {
		p := newPlatform(t)
		p.route("api /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "Invalid model name passed in model=chat-default\n" + strings.Repeat("x", 300)}})
		})
		got := p.run(p.env())
		want(t, got, "api-chat", LevelFail, "HTTP 400", "Invalid model name", "jazo model list", "--model")
		if n := len([]rune(got["api-chat"].Detail)); n > 320 {
			t.Errorf("detail of %d characters: the error of the API is not bounded", n)
		}
	})
	t.Run("backend down", func(t *testing.T) {
		p := newPlatform(t)
		p.status("api /v1/chat/completions", http.StatusServiceUnavailable)
		want(t, p.run(p.env()), "api-chat", LevelFail, "HTTP 503", "jazo status")
	})
}

// The gateway names the key it refuses by its last characters: no part of a
// key reaches a result, even one the exact value does not match.
func TestChat_refusalHidesAbbreviatedKey(t *testing.T) {
	p := newPlatform(t)
	tail := testKey[len(testKey)-4:]
	p.route("api /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{
			"message": "Authentication Error, Invalid proxy server token passed. Received API Key = sk-..." + tail + ", unable to find token",
		}})
	})
	got := p.run(p.env())
	want(t, got, "api-chat", LevelFail, "HTTP 401", "Received API Key = ***", "admin.key")
	if detail := got["api-chat"].Detail; strings.Contains(detail, tail) {
		t.Errorf("detail shows the end of the key: %q", detail)
	}
}

// Review focus 3: the admin key never reaches a result, the printed report
// or the report file, even when the platform echoes it in an error.
func TestReport_neverContainsKeys(t *testing.T) {
	p := newPlatform(t)
	p.route("api /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{
			"message": "Authentication Error, invalid key: " + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
		}})
	})
	p.route("grafana /api/health", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+testKey+".example.com:"+p.port+"/", http.StatusFound)
	})
	p.refuse(testKey) // the host of the redirection: its name is the key
	results := Run(context.Background(), ReadChecks(p.env()), 10*time.Second, nil)
	got := byName(results)
	want(t, got, "api-chat", LevelFail, "HTTP 401", "invalid key: ***", "admin.key")
	want(t, got, "grafana", LevelFail, "***.example.com:"+p.port+" injoignable")

	report := Report{Started: time.Now(), Cluster: "jazo", Profile: "cloud", Domain: testDomain, Results: results}
	path := filepath.Join(t.TempDir(), "report.json")
	if err := report.WriteJSON(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var printed strings.Builder
	report.Print(&printed)
	for name, text := range map[string]string{"report file": string(raw), "printed report": printed.String()} {
		if strings.Contains(text, testKey) {
			t.Errorf("the %s holds the admin key", name)
		}
	}
}

func TestAuth_fails(t *testing.T) {
	doc := "auth /realms/jazo/.well-known/openid-configuration"
	t.Run("other issuer", func(t *testing.T) {
		p := newPlatform(t)
		p.route(doc, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"issuer": "http://keycloak.jazo-auth.svc/realms/jazo"})
		})
		got := p.run(p.env())
		onlyFailure(t, got, "auth")
		want(t, got, "auth", LevelFail, "http://keycloak.jazo-auth.svc/realms/jazo", "n'est pas "+p.url("auth")+"/realms/jazo")
	})
	t.Run("realm absent", func(t *testing.T) {
		p := newPlatform(t)
		p.status(doc, http.StatusNotFound)
		want(t, p.run(p.env()), "auth", LevelFail, "HTTP 404", "realm jazo")
	})
	t.Run("not a document", func(t *testing.T) {
		p := newPlatform(t)
		p.route(doc, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) })
		want(t, p.run(p.env()), "auth", LevelFail, "document OIDC illisible")
	})
}

func TestGrafana_fails(t *testing.T) {
	p := newPlatform(t)
	p.status("grafana /api/health", http.StatusServiceUnavailable)
	got := p.run(p.env())
	onlyFailure(t, got, "grafana")
	want(t, got, "grafana", LevelFail, p.url("grafana")+"/api/health → HTTP 503")
}

func TestSSO_fails(t *testing.T) {
	t.Run("login stays on Grafana", func(t *testing.T) {
		p := newPlatform(t)
		p.route("grafana /login/generic_oauth", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("login")) })
		got := p.run(p.env())
		onlyFailure(t, got, "sso")
		want(t, got, "sso", LevelFail, "aboutit sur grafana.example.com:"+p.port, "attendu : auth.example.com:"+p.port, "generic_oauth")
	})
	t.Run("login page in error", func(t *testing.T) {
		p := newPlatform(t)
		p.status("auth /realms/jazo/protocol/openid-connect/auth", http.StatusBadRequest)
		want(t, p.run(p.env()), "sso", LevelFail, "auth.example.com:"+p.port+" répond HTTP 400")
	})
	t.Run("redirection loop", func(t *testing.T) {
		p := newPlatform(t)
		p.route("grafana /login/generic_oauth", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, p.url("grafana")+"/login/generic_oauth", http.StatusFound)
		})
		want(t, p.run(p.env()), "sso", LevelFail, "plus de 5 redirections")
		if n := p.hit("grafana /login/generic_oauth"); n != maxRedirects {
			t.Errorf("%d requests, want %d", n, maxRedirects)
		}
	})
}

// The cloud profile writes the HTTPS port in the addresses it hands to Grafana
// and to the console (https://auth.<domain>:443) while Keycloak and the local
// state omit it: both forms name the same address, as jazo-api already holds.
func TestChecks_defaultPortWrittenOrOmitted(t *testing.T) {
	p := newPlatform(t)
	bare := func(host string) string { return "https://" + host + "." + testDomain }
	for name := range p.st.Endpoints {
		p.st.Endpoints[name] = bare(name)
	}
	p.st.Config.Ports.HTTPS = 443
	withPort := bare("auth") + ":443" + realmPath
	p.route("auth /realms/jazo/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"issuer": bare("auth") + realmPath})
	})
	p.route("grafana /login/generic_oauth", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, withPort+"/protocol/openid-connect/auth?client_id=grafana", http.StatusFound)
	})
	p.route("console /console-config.json", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"issuer": withPort})
	})
	got := p.run(p.env())
	for name, r := range got {
		if r.Level == LevelFail {
			t.Errorf("%s failed: %s", name, r.Detail)
		}
	}
	want(t, got, "auth", LevelOK)
	want(t, got, "sso", LevelOK, "auth."+testDomain)
	want(t, got, "console", LevelOK)
}

func TestSameAddress(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"https://auth.example.com/realms/jazo", "https://auth.example.com:443/realms/jazo", true},
		{"http://auth.example.com:80/realms/jazo", "http://auth.example.com/realms/jazo", true},
		{"https://Auth.Example.com/realms/jazo", "https://auth.example.com/realms/jazo", true},
		{"https://auth.example.com:8443/realms/jazo", "https://auth.example.com:8443/realms/jazo", true},
		{"https://auth.example.com:8443/realms/jazo", "https://auth.example.com/realms/jazo", false},
		{"https://auth.example.com:80/realms/jazo", "https://auth.example.com/realms/jazo", false},
		{"http://auth.example.com/realms/jazo", "https://auth.example.com/realms/jazo", false},
		{"https://auth.autre.example/realms/jazo", "https://auth.example.com/realms/jazo", false},
		{"https://auth.example.com/realms/other", "https://auth.example.com/realms/jazo", false},
		{"https://auth.example.com/realms/jazo/", "https://auth.example.com/realms/jazo", false},
		{"", "https://auth.example.com/realms/jazo", false},
		{"pas une adresse", "pas une adresse", true},
	} {
		if got := sameAddress(c.a, c.b); got != c.same {
			t.Errorf("sameAddress(%q, %q) = %v, want %v", c.a, c.b, got, c.same)
		}
	}
}

func TestChatUI(t *testing.T) {
	t.Run("fails", func(t *testing.T) {
		p := newPlatform(t)
		p.status("chat /health", http.StatusBadGateway)
		got := p.run(p.env())
		onlyFailure(t, got, "chat-ui")
		want(t, got, "chat-ui", LevelFail, "/health → HTTP 502")
	})
	t.Run("skipped without address", func(t *testing.T) {
		p := newPlatform(t)
		delete(p.st.Endpoints, "chat")
		got := p.run(p.env())
		want(t, got, "chat-ui", LevelSkip, "chat")
		if p.hit("chat /health") != 0 {
			t.Error("the chat was called without an address in the state")
		}
	})
}

func TestConsole(t *testing.T) {
	t.Run("other issuer", func(t *testing.T) {
		p := newPlatform(t)
		p.route("console /console-config.json", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"issuer": "https://auth.autre.example/realms/jazo"})
		})
		got := p.run(p.env())
		onlyFailure(t, got, "console")
		want(t, got, "console", LevelFail, "https://auth.autre.example/realms/jazo", "attendu : "+p.url("auth")+"/realms/jazo")
	})
	t.Run("configuration absent", func(t *testing.T) {
		p := newPlatform(t)
		p.status("console /console-config.json", http.StatusNotFound)
		want(t, p.run(p.env()), "console", LevelFail, "/console-config.json → HTTP 404")
	})
	t.Run("configuration unreadable", func(t *testing.T) {
		p := newPlatform(t)
		p.route("console /console-config.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) })
		want(t, p.run(p.env()), "console", LevelFail, "illisible")
	})
	t.Run("jazo-api down", func(t *testing.T) {
		p := newPlatform(t)
		p.status("console /healthz", http.StatusBadGateway)
		want(t, p.run(p.env()), "console", LevelFail, "/healthz → HTTP 502")
	})
	t.Run("skipped without configuration", func(t *testing.T) {
		p := newPlatform(t)
		p.st.Config = nil
		want(t, p.run(p.env()), "console", LevelSkip)
	})
}

func TestAudit(t *testing.T) {
	t.Run("reads the journal of the tenant since the call", func(t *testing.T) {
		p := newPlatform(t)
		p.st.Tenant = "acme"
		start := time.Now()
		got := p.run(p.env())
		want(t, got, "audit", LevelOK, "locataire acme")
		f := p.audit.filters[0]
		if f.Tenant != "acme" || f.Limit != auditLimit || f.EndUser != "" {
			t.Errorf("filter = %+v", f)
		}
		if f.Since.After(start) || f.Since.Before(start.Add(-auditSkew-time.Minute)) {
			t.Errorf("Since = %v, want %v before the call", f.Since, auditSkew)
		}
		// Review focus: no address of a user in a result.
		for name, r := range got {
			if strings.Contains(r.Detail+r.Fix, "alice@") {
				t.Errorf("%s shows the address of a user: %s", name, r.Detail)
			}
		}
	})
	t.Run("tenant of a J1 state is default", func(t *testing.T) {
		p := newPlatform(t)
		p.st.Tenant = ""
		want(t, p.run(p.env()), "audit", LevelOK, "locataire default")
		if got := p.audit.filters[0].Tenant; got != DefaultTenant {
			t.Errorf("tenant = %q, want %q", got, DefaultTenant)
		}
	})
	t.Run("waits for the entry", func(t *testing.T) {
		fastAudit(t)
		p := newPlatform(t)
		p.audit.after = 3
		want(t, p.run(p.env()), "audit", LevelOK)
		if p.audit.calls != 4 {
			t.Errorf("%d readings of the journal, want 4", p.audit.calls)
		}
	})
	t.Run("survives a failed reading", func(t *testing.T) {
		fastAudit(t)
		p := newPlatform(t)
		p.audit.err = errors.New("port-forward perdu")
		go func() {
			time.Sleep(50 * time.Millisecond)
			p.audit.mu.Lock()
			p.audit.err = nil
			p.audit.mu.Unlock()
		}()
		want(t, p.run(p.env()), "audit", LevelOK)
	})
	t.Run("fails when the call never appears", func(t *testing.T) {
		fastAudit(t)
		p := newPlatform(t)
		p.audit.entries = []audit.Entry{{ID: "chatcmpl-autre", Tenant: DefaultTenant, Model: DefaultModel}}
		env := p.env()
		env.AuditWait = 100 * time.Millisecond
		start := time.Now()
		got := p.run(env)
		onlyFailure(t, got, "audit")
		want(t, got, "audit", LevelFail, "n'apparaît pas dans le journal d'audit du locataire default", "jazo-monitoring", "jazo audit")
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("the run took %v for an audit wait of 100ms", d)
		}
		if p.audit.calls < 2 {
			t.Errorf("%d reading of the journal, want several", p.audit.calls)
		}
	})
	t.Run("fails with the last error", func(t *testing.T) {
		fastAudit(t)
		p := newPlatform(t)
		p.audit.err = errors.New("Loki injoignable : connexion refusée")
		env := p.env()
		env.AuditWait = 50 * time.Millisecond
		want(t, p.run(env), "audit", LevelFail, "dernière erreur : Loki injoignable")
	})
	t.Run("fails without a journal", func(t *testing.T) {
		p := newPlatform(t)
		env := p.env()
		env.Audit = nil
		want(t, p.run(env), "audit", LevelFail, "journal d'audit inaccessible")
	})
	t.Run("fails without the id of the call", func(t *testing.T) {
		p := newPlatform(t)
		p.route("api /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, chatAnswer("", "Bonjour !", ""))
		})
		got := p.run(p.env())
		want(t, got, "api-chat", LevelOK)
		want(t, got, "audit", LevelFail, "identifiant")
		if p.audit.calls != 0 {
			t.Error("the journal was read without an id to look for")
		}
	})
	t.Run("skipped when the call failed", func(t *testing.T) {
		p := newPlatform(t)
		p.status("api /v1/chat/completions", http.StatusInternalServerError)
		want(t, p.run(p.env()), "audit", LevelSkip, "api-chat")
		if p.audit.calls != 0 {
			t.Error("the journal was read although the call failed")
		}
	})
}

func TestReadChecks_defaults(t *testing.T) {
	p := newPlatform(t)
	var model string
	p.route("api /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		writeJSON(w, http.StatusOK, chatAnswer(testChatID, "Bonjour !", ""))
	})
	env := p.env()
	env.Model, env.AuditWait, env.Facts = "", 0, nil
	got := p.run(env)
	want(t, got, "api-chat", LevelOK, DefaultModel)
	want(t, got, "kubernetes", LevelOK)
	if model != DefaultModel {
		t.Errorf("model = %q, want %q", model, DefaultModel)
	}
}

func TestHTTPClient(t *testing.T) {
	p := newPlatform(t)
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.crt")
	write(t, ca, string(p.caPEM), 0o644)

	t.Run("trusts the given authority", func(t *testing.T) {
		hc, err := HTTPClient(ca)
		if err != nil {
			t.Fatal(err)
		}
		if hc.Timeout != requestTimeout {
			t.Errorf("Timeout = %v, want %v", hc.Timeout, requestTimeout)
		}
		pool := hc.Transport.(*http.Transport).TLSClientConfig.RootCAs
		env := p.env()
		env.HTTP = p.client(pool)
		want(t, p.run(env), "tls", LevelOK)
	})
	t.Run("system roots alone refuse a private authority", func(t *testing.T) {
		hc, err := HTTPClient("")
		if err != nil {
			t.Fatal(err)
		}
		env := p.env()
		env.HTTP = p.client(hc.Transport.(*http.Transport).TLSClientConfig.RootCAs)
		want(t, p.run(env), "tls", LevelFail, "certificat")
	})
	t.Run("unreadable file", func(t *testing.T) {
		if _, err := HTTPClient(filepath.Join(dir, "absent.crt")); err == nil || !strings.Contains(err.Error(), "autorité de certification") {
			t.Errorf("err = %v, want an error naming the authority", err)
		}
	})
	t.Run("not a certificate", func(t *testing.T) {
		bad := filepath.Join(dir, "bad.crt")
		write(t, bad, "pas un certificat", 0o644)
		if _, err := HTTPClient(bad); err == nil || !strings.Contains(err.Error(), "PEM") {
			t.Errorf("err = %v, want an error about PEM", err)
		}
	})
	t.Run("stops after five redirections", func(t *testing.T) {
		hits := 0
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			http.Redirect(w, r, srv.URL+"/again", http.StatusFound)
		}))
		defer srv.Close()
		hc, err := HTTPClient("")
		if err != nil {
			t.Fatal(err)
		}
		resp, err := hc.Get(srv.URL)
		if err == nil {
			_ = resp.Body.Close()
		}
		if !errors.Is(err, errTooManyRedirects) || hits != maxRedirects {
			t.Errorf("err = %v after %d requests, want %v after %d", err, hits, errTooManyRedirects, maxRedirects)
		}
	})
}
