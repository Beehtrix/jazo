// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestTableCell runs without a cluster: go test -tags e2e -run TestTableCell ./test/e2e/
func TestTableCell(t *testing.T) {
	out := "NOM      AFFICHAGE             PRÊT                      QUOTA JETONS/MOIS  USAGE DU MOIS  BLOQUÉ\n" +
		"beta     -                     non (LiteLLMUnavailable)  illimité           0              non\n" +
		"default  Locataire par défaut  oui                       illimité           10             non\n"
	for _, c := range []struct {
		name, header, want string
		found              bool
	}{
		{"default", "PRÊT", "oui", true},
		{"beta", "PRÊT", "non (LiteLLMUnavailable)", true},
		{"default", "AFFICHAGE", "Locataire par défaut", true},
		{"acme", "PRÊT", "", false},
		{"default", "ABSENT", "", false},
	} {
		got, found := tableCell(out, c.name, c.header)
		if got != c.want || found != c.found {
			t.Errorf("tableCell(%s, %s) = %q, %v; want %q, %v", c.name, c.header, got, found, c.want, c.found)
		}
	}
}

// TestEmbeddingDim runs without a cluster: go test -tags e2e -run TestEmbeddingDim ./test/e2e/
func TestEmbeddingDim(t *testing.T) {
	for _, c := range []struct {
		body string
		want int
		err  bool
	}{
		{`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,-0.2,3e-2]}],"model":"embed-default"}`, 3, false},
		{`{"data":[]}`, 0, false},
		{`{"data":[{"embedding":["x"]}]}`, 0, true},
		{`not json`, 0, true},
	} {
		got, err := embeddingDim([]byte(c.body))
		if got != c.want || (err != nil) != c.err {
			t.Errorf("embeddingDim(%s) = %d, %v; want %d, error %v", c.body, got, err, c.want, c.err)
		}
	}
}

// TestMinimalPDF checks the cross-reference table of the PDF uploaded to Open
// WebUI: each offset points at its object.
func TestMinimalPDF(t *testing.T) {
	b := string(minimalPDF("JAZO e2e"))
	if !strings.HasPrefix(b, "%PDF-1.4\n") || !strings.HasSuffix(b, "%%EOF\n") {
		t.Fatalf("not a PDF: %q", b)
	}
	_, xref, ok := strings.Cut(b, "\nxref\n0 6\n0000000000 65535 f \n")
	if !ok {
		t.Fatalf("no xref table: %q", b)
	}
	for i, line := range strings.Split(xref, "\n")[:5] {
		off, err := strconv.Atoi(strings.Fields(line)[0])
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("%d 0 obj\n", i+1); !strings.HasPrefix(b[off:], want) {
			t.Errorf("offset %d of object %d points at %q", off, i+1, b[off:off+10])
		}
	}
}

// TestRedact: the diagnostics and the logs never carry a platform secret.
func TestRedact(t *testing.T) {
	in := strings.Join([]string{
		"key sk-abcdef123456",
		"Authorization: Bearer jzmcp-0123456789abcdef",
		"session eyJhbGciOiJIUzI1NiJ9.eyJpZCI6IjEifQ.c2lnbmF0dXJl",
		"Cookie: token=abc.def; oauth_session_id=s3cr3t; KEYCLOAK_IDENTITY=kcid",
		"Authorization: bearer opaque-token-value-0123",
		"explicit hunter2",
		"GENERIC_LOGGER_HEADERS=X-Jazo-Audit-Token=jzaud-feedface0123456789",
	}, "\n")
	out := redact(in, "hunter2")
	for _, leak := range []string{"abcdef123456", "0123456789abcdef", "eyJpZCI6IjEifQ", "abc.def", "s3cr3t", "kcid", "opaque-token-value", "hunter2", "feedface0123456789"} {
		if strings.Contains(out, leak) {
			t.Errorf("redact leaks %q:\n%s", leak, out)
		}
	}
	if row := "jazo-platform  http://x/mcp  bearer  défini  administrateurs"; redact(row) != row {
		t.Errorf("redact masks a table row of jazo chat tool list: %q", redact(row))
	}
	if strings.Contains(redact(`{"max_tokens":16} max_tokens=16`), "***") {
		t.Error("redact masks max_tokens")
	}
}

// TestConsoleURL runs without a cluster: go test -tags e2e -run TestConsoleURL ./test/e2e/
func TestConsoleURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.127.0.0.1.sslip.io:8443":  "https://console.127.0.0.1.sslip.io:8443",
		"https://api.127.0.0.1.sslip.io:8443/": "https://console.127.0.0.1.sslip.io:8443",
		"https://api.lab.jazo-groupe.fr":       "https://console.lab.jazo-groupe.fr",
	} {
		got, err := consoleURL(in)
		if err != nil || got != want {
			t.Errorf("consoleURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := consoleURL("https://chat.example.org"); err == nil {
		t.Error("consoleURL of a non-api host: want an error")
	}
}

// TestPSQLInt runs without a cluster: go test -tags e2e -run TestPSQLInt ./test/e2e/
func TestPSQLInt(t *testing.T) {
	for _, c := range []struct {
		out     string
		want    int
		wantErr bool
	}{
		{"0\n", 0, false},
		{" 12 \n", 12, false},
		{"", 0, true},
		{"ERROR:  relation does not exist\n", 0, true},
		{"1\n2\n", 0, true},
	} {
		got, err := psqlInt(c.out)
		if got != c.want || (err != nil) != c.wantErr {
			t.Errorf("psqlInt(%q) = %d, %v; want %d, error=%v", c.out, got, err, c.want, c.wantErr)
		}
	}
}

// TestSQLToken runs without a cluster: go test -tags e2e -run TestSQLToken ./test/e2e/
func TestSQLToken(t *testing.T) {
	for s, ok := range map[string]bool{"e2e-retention-ab12": true, "default": true, "": false, "a'b": false, "a b": false, "e2e-retention-ab@example.org": true, `a"b`: false, "a;b": false} {
		if got := sqlToken(s) == nil; got != ok {
			t.Errorf("sqlToken(%q) accepted = %v, want %v", s, got, ok)
		}
	}
}

// TestWorkingSetOf runs without a cluster: go test -tags e2e -run TestWorkingSetOf ./test/e2e/
func TestWorkingSetOf(t *testing.T) {
	for _, c := range []struct {
		out  string
		want string
	}{
		{"jazo-api-6d9c7b8f4-x2x9q   3m   14Mi\n", "14Mi"},
		{"jazo-api-6d9c7b8f4-x2x9q   3m   14Mi\njazo-api-6d9c7b8f4-aaaaa   1m   16Mi\n", "14Mi, 16Mi"},
		{"", "unavailable"},
		{"error: Metrics API not available", "unavailable"},
		{"jazo-api-x   3m\n", "unavailable"},
	} {
		if got := workingSetOf(c.out); got != c.want {
			t.Errorf("workingSetOf(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}

// TestSplitImageRef runs without a cluster: go test -tags e2e -run TestSplitImageRef ./test/e2e/
func TestSplitImageRef(t *testing.T) {
	for _, c := range []struct {
		in, repo, tag string
		ok            bool
	}{
		{"k3d-jazo-e2e-registry:5000/jazo/api:v0.1.0-abc", "jazo/api", "v0.1.0-abc", true},
		{"registry.example/jazo/api:dev", "jazo/api", "dev", true},
		{"jazo/api", "", "", false},
		{"k3d-x:5000/jazo/api@sha256:abcd", "", "", false},
	} {
		repo, tag, ok := splitImageRef(c.in)
		if repo != c.repo || tag != c.tag || ok != c.ok {
			t.Errorf("splitImageRef(%q) = %q, %q, %v; want %q, %q, %v", c.in, repo, tag, ok, c.repo, c.tag, c.ok)
		}
	}
}

// TestManifestSize runs without a cluster: go test -tags e2e -run TestManifestSize ./test/e2e/
func TestManifestSize(t *testing.T) {
	size, next, err := manifestSize([]byte(`{"schemaVersion":2,"config":{"size":100},"layers":[{"size":1000},{"size":2000}]}`))
	if err != nil || size != 3100 || next != "" {
		t.Errorf("image manifest: %d, %q, %v; want 3100, no next", size, next, err)
	}
	size, next, err = manifestSize([]byte(`{"schemaVersion":2,"manifests":[{"digest":"sha256:aa"},{"digest":"sha256:bb"}]}`))
	if err != nil || size != 0 || next != "sha256:aa" {
		t.Errorf("index: %d, %q, %v; want the first manifest sha256:aa", size, next, err)
	}
	if _, _, err = manifestSize([]byte(`not json`)); err == nil {
		t.Error("invalid JSON: want an error")
	}
	if _, _, err = manifestSize([]byte(`{"schemaVersion":2}`)); err == nil {
		t.Error("no layers and no manifests: want an error")
	}
}

// TestTenantReady runs without a cluster: go test -tags e2e -run TestTenantReady ./test/e2e/
// The body is the answer of GET /api/v1/tenants/{tenant} observed on a
// cluster (internal/api/tenants.go, tenantView under the key "tenant").
func TestTenantReady(t *testing.T) {
	body := `{"tenant":{"name":"equipe-e2e","displayName":"Équipe e2e","gpuQuota":"1","tokenQuotaPerMonth":5000000,"allowedModels":["chat-default"],"ready":true,"quotaExceeded":false,"usage":{"month":"2026-11","tokens":0}}}`
	if ok, err := tenantReady(body); !ok || err != nil {
		t.Errorf("tenantReady(ready tenant) = %v, %v; want true", ok, err)
	}
	if ok, err := tenantReady(strings.Replace(body, `"ready":true`, `"ready":false`, 1)); ok || err != nil {
		t.Errorf("tenantReady(not ready) = %v, %v; want false", ok, err)
	}
	if _, err := tenantReady(`{"ready":true}`); err == nil {
		t.Error("tenantReady(unwrapped body): want an error, the key tenant is missing")
	}
	if _, err := tenantReady(`nope`); err == nil {
		t.Error("tenantReady(not JSON): want an error")
	}
}

// TestConsoleJourneyEnv runs without a cluster: go test -tags e2e -run TestConsoleJourneyEnv ./test/e2e/
func TestConsoleJourneyEnv(t *testing.T) {
	admin := journeyUser{"e2e-web-adm-1", "pw-admin-Aa1!"}
	tadmin := journeyUser{"e2e-web-tadm-2", "pw-tadmin-Aa1!"}
	base := []string{"PATH=/usr/bin:/bin", "HOME=/home/x", "E2E_ADMIN_PASSWORD=stale"}
	env := consoleJourneyEnv(base, "/repo", "https://console.127.0.0.1.sslip.io:8443", admin, tadmin)
	// The last value of a key is the one os/exec keeps.
	last := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		last[k] = v
	}
	for k, want := range map[string]string{
		"PATH":                      "/repo/.tools/node/bin:/usr/bin:/bin",
		"PLAYWRIGHT_BROWSERS_PATH":  "/repo/.tools/ms-playwright",
		"NEXT_TELEMETRY_DISABLED":   "1",
		"PLAYWRIGHT_NO_COPY_PROMPT": "1",
		"HOME":                      "/home/x",
		"CONSOLE_URL":               "https://console.127.0.0.1.sslip.io:8443",
		"E2E_ADMIN_USER":            admin.name,
		"E2E_ADMIN_PASSWORD":        admin.password,
		"E2E_TENANT_ADMIN_USER":     tadmin.name,
		"E2E_TENANT_ADMIN_PASSWORD": tadmin.password,
	} {
		if last[k] != want {
			t.Errorf("%s = %q, want %q", k, last[k], want)
		}
	}
	if base[2] != "E2E_ADMIN_PASSWORD=stale" || len(base) != 3 {
		t.Errorf("consoleJourneyEnv changed its base: %q", base)
	}
	// No credential on the command line, and the output is redacted.
	for _, a := range consoleJourneyArgs {
		for _, sec := range []string{admin.password, tadmin.password} {
			if strings.Contains(a, sec) {
				t.Errorf("argument %q carries a password", a)
			}
		}
	}
	if got := redact("fill(\"pw-admin-Aa1!\") pw-tadmin-Aa1!", admin.password, tadmin.password); strings.Contains(got, "pw-") {
		t.Errorf("redact left a password: %q", got)
	}
}

// TestRedact_authorizationCode runs without a cluster: the call log of a
// failed waitForURL lists the addresses of the OIDC round trip.
func TestRedact_authorizationCode(t *testing.T) {
	in := "https://console.x/auth/callback/?code=c0de-1234.abcd&state=5747e&session_state=ss1 " +
		"https://auth.x/realms/jazo/login-actions/authenticate?session_code=SC-99&execution=e1"
	out := redact(in)
	for _, leak := range []string{"c0de-1234", "5747e", "ss1", "SC-99"} {
		if strings.Contains(out, leak) {
			t.Errorf("redact leaks %q: %s", leak, out)
		}
	}
	if !strings.Contains(out, "session_state=***") {
		t.Errorf("redact does not mask session_state: %s", out)
	}
	for _, kept := range []string{"execution=e1", "error_code=E7", "status_code=504"} {
		if !strings.Contains(redact(out+" "+kept), kept) {
			t.Errorf("redact masks %q", kept)
		}
	}
}

// TestGetLoginPage runs without a cluster: 502, 503 and 504 are retried with
// a new cookie jar, three attempts at most; any other status is final.
func TestGetLoginPage(t *testing.T) {
	for _, c := range []struct {
		name       string
		statuses   []int
		wantStatus int
		wantCalls  int32
	}{
		{"504 then 200", []int{504, 200}, 200, 2},
		{"502, 503, then 200", []int{502, 503, 200}, 200, 3},
		{"three 504", []int{504, 504, 504, 200}, 504, 3},
		{"400 is final", []int{400, 200}, 400, 1},
		{"200 at once", []int{200}, 200, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if _, err := r.Cookie("try"); err == nil {
					t.Errorf("attempt %d carries a cookie of the previous attempt", n)
				}
				http.SetCookie(w, &http.Cookie{Name: "try", Value: fmt.Sprint(n)})
				w.WriteHeader(c.statuses[n-1])
			}))
			defer srv.Close()
			_, jar, resp, _, err := getLoginPage(context.Background(), t, srv.Client().Transport, srv.URL+"/login", "/login", time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != c.wantStatus || calls.Load() != c.wantCalls || jar == nil {
				t.Errorf("status %d after %d calls, want %d after %d", resp.StatusCode, calls.Load(), c.wantStatus, c.wantCalls)
			}
		})
	}
}

// TestWatchFirstCall runs without a cluster: go test -tags e2e -run TestWatchFirstCall ./test/e2e/
func TestWatchFirstCall(t *testing.T) {
	t.Run("the third try succeeds", func(t *testing.T) {
		var calls atomic.Int32
		start := time.Now()
		res := <-watchFirstCall(context.Background(), start, 20*time.Millisecond, func(context.Context) error {
			if calls.Add(1) < 3 {
				return fmt.Errorf("admin key not written yet")
			}
			return nil
		})
		elapsed := time.Since(start)
		if res.err != nil {
			t.Fatalf("err = %v, want nil", res.err)
		}
		if res.after < 40*time.Millisecond || res.after > elapsed {
			t.Errorf("after = %s, want between two intervals (40ms) and the time waited (%s)", res.after, elapsed)
		}
		time.Sleep(60 * time.Millisecond)
		if n := calls.Load(); n != 3 {
			t.Errorf("%d tries, want 3: the watch stops at the first success", n)
		}
	})

	t.Run("the context ends before any success", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var calls atomic.Int32
		ch := watchFirstCall(ctx, time.Now(), 10*time.Millisecond, func(ctx context.Context) error {
			calls.Add(1)
			if err := ctx.Err(); err != nil {
				return err
			}
			return fmt.Errorf("503 from the gateway")
		})
		time.Sleep(35 * time.Millisecond)
		cancel()
		res := <-ch
		if res.err == nil {
			t.Fatalf("err = nil after %s, want the last error", res.after)
		}
		// The error of a try cut by the end of the watch does not hide the last real one.
		if !strings.Contains(res.err.Error(), "503 from the gateway") {
			t.Errorf("err = %v, want it to carry the last error of a try", res.err)
		}
		if calls.Load() < 2 {
			t.Errorf("%d tries in 35 ms at a 10 ms interval, want at least 2", calls.Load())
		}
	})
}
