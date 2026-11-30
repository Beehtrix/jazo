// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/api"
	"jazo.ai/platform/internal/api/auth/fakeissuer"
	"jazo.ai/platform/internal/product"
)

const testConsole = "http://127.0.0.1:8787"

// testDev is a development server without TLS: the issuer address behind an
// httptest server.
func testDev(t *testing.T) (*devServer, *httptest.Server) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	iss := fakeissuer.New(key)
	d := newDevServer(config{lifetime: fakeissuer.DefaultTokenLifetime}, iss, testConsole, api.Options{})
	srv := httptest.NewServer(d.issuerMux())
	t.Cleanup(srv.Close)
	iss.SetBaseURL(srv.URL)
	return d, srv
}

var noFollow = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func post(t *testing.T, u string) int {
	t.Helper()
	resp, err := noFollow.Post(u, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// signIn signs persona in through the realm and returns its refresh token.
func signIn(t *testing.T, srv *httptest.Server, persona string) string {
	t.Helper()
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	ep := srv.URL + "/realms/jazo/protocol/openid-connect/"
	form := url.Values{"response_type": {"code"}, "client_id": {"jazo-console"}, "redirect_uri": {testConsole + "/auth/callback/"},
		"scope": {"openid"}, "state": {"s"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"}, "persona": {persona}}
	resp, err := noFollow.PostForm(ep+"auth", form)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	tok, err := noFollow.PostForm(ep+"token", url.Values{"grant_type": {"authorization_code"}, "client_id": {"jazo-console"},
		"code": {loc.Query().Get("code")}, "redirect_uri": {testConsole + "/auth/callback/"}, "code_verifier": {verifier}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tok.Body.Close() }()
	var body struct {
		Refresh string `json:"refresh_token"`
	}
	_ = json.NewDecoder(tok.Body).Decode(&body)
	if tok.StatusCode != http.StatusOK || body.Refresh == "" {
		t.Fatalf("sign-in of %s: token %d", persona, tok.StatusCode)
	}
	return body.Refresh
}

func renew(t *testing.T, srv *httptest.Server, refresh string) int {
	t.Helper()
	resp, err := noFollow.PostForm(srv.URL+"/realms/jazo/protocol/openid-connect/token",
		url.Values{"grant_type": {"refresh_token"}, "client_id": {"jazo-console"}, "refresh_token": {refresh}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestDevRoutes_revoke(t *testing.T) {
	_, srv := testDev(t)
	refresh := signIn(t, srv, "chef-a")
	other := signIn(t, srv, "admin")
	if s := post(t, srv.URL+"/__dev/revoke?persona=inconnu"); s != http.StatusNotFound {
		t.Fatalf("unknown persona: %d, want 404", s)
	}
	if s := post(t, srv.URL+"/__dev/revoke?persona=chef-a"); s != http.StatusNoContent {
		t.Fatalf("revoke: %d, want 204", s)
	}
	if s := renew(t, srv, refresh); s != http.StatusBadRequest {
		t.Fatalf("renewal after revoke: %d, want 400", s)
	}
	if s := renew(t, srv, other); s != http.StatusOK {
		t.Fatalf("another persona's renewal: %d, want 200", s)
	}
	if s := post(t, srv.URL+"/__dev/reset"); s != http.StatusNoContent {
		t.Fatalf("reset: %d", s)
	}
	if s := renew(t, srv, signIn(t, srv, "chef-a")); s != http.StatusOK {
		t.Fatalf("renewal after reset: %d, want 200", s)
	}
}

func TestDevRoutes_failToken(t *testing.T) {
	_, srv := testDev(t)
	refresh := signIn(t, srv, "admin")
	if s := post(t, srv.URL+"/__dev/fail?backend=grafana"); s != http.StatusBadRequest {
		t.Fatalf("unknown backend: %d, want 400", s)
	}
	if s := post(t, srv.URL+"/__dev/fail?backend=token"); s != http.StatusNoContent {
		t.Fatalf("fail token: %d, want 204", s)
	}
	if s := renew(t, srv, refresh); s != http.StatusServiceUnavailable {
		t.Fatalf("renewal while the token endpoint is down: %d, want 503", s)
	}
	_ = post(t, srv.URL+"/__dev/reset")
	if s := renew(t, srv, signIn(t, srv, "admin")); s != http.StatusOK {
		t.Fatalf("renewal after reset: %d, want 200", s)
	}
}

func TestDevRoutes_failBackends(t *testing.T) {
	d, srv := testDev(t)
	for _, b := range []string{"loki", "prometheus"} {
		if s := post(t, srv.URL+"/__dev/fail?backend="+b); s != http.StatusNoContent {
			t.Fatalf("fail %s: %d", b, s)
		}
	}
	if !d.current.audit.down.Load() || !d.current.metrics.down.Load() {
		t.Fatal("loki or prometheus not down")
	}
	_ = post(t, srv.URL+"/__dev/reset")
	if d.current.audit.down.Load() || d.current.metrics.down.Load() {
		t.Fatal("reset left a backend down")
	}
}

func TestIssuerHome(t *testing.T) {
	_, srv := testDev(t)
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	page := string(body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("home: %d CSP %q", resp.StatusCode, resp.Header.Get("Content-Security-Policy"))
	}
	for _, want := range []string{`lang="fr"`, "admin", "chef-a", "lecteur-a", "sans-role", `href="` + testConsole + `/"`} {
		if !strings.Contains(page, want) {
			t.Errorf("home page lacks %q", want)
		}
	}
	if strings.Contains(page, "eyJ") || strings.Contains(strings.ToLower(page), "private key") {
		t.Error("home page carries a token or a key")
	}
	if r2, _ := http.Get(srv.URL + "/autre"); r2.StatusCode != http.StatusNotFound {
		t.Errorf("/autre: %d, want 404", r2.StatusCode)
	}
}

func TestAuditEntries_uniqueIDs(t *testing.T) {
	seen := map[string]bool{}
	hostileIDs := 0
	for _, e := range auditEntries(time.Now()) {
		if seen[e.ID] {
			t.Errorf("duplicate audit id %.40q", e.ID)
		}
		seen[e.ID] = true
		if !strings.HasPrefix(e.ID, "chatcmpl-dev-") {
			hostileIDs++
		}
	}
	if len(seen) != 100 || hostileIDs != 10 {
		t.Fatalf("%d distinct ids, %d hostile; want 100 and 10", len(seen), hostileIDs)
	}
}

// The hostile tenant carries markup, a bidirectional override and more than
// 10 000 characters in its display name, for the browser tests.
func TestSeed_hostileTenant(t *testing.T) {
	tn, ok := seedProduct(time.Now()).Tenant(hostileTenant)
	if !ok {
		t.Fatalf("tenant %q not seeded", hostileTenant)
	}
	d := tn.Spec.DisplayName
	for _, want := range []string{"<script>alert(", "onerror=", "\u202e"} {
		if !strings.Contains(d, want) {
			t.Errorf("display name lacks %q", want)
		}
	}
	if len(d) < 10_000 {
		t.Errorf("display name of %d bytes, want 10 000 at least", len(d))
	}
}

// A model applied through the API is pending, then runs once modelStart has
// passed, with its minimum of ready replicas, so that the console sees its
// phase change; one deleted meanwhile does not come back.
func TestSeed_modelStartsAfterApply(t *testing.T) {
	p := seedProduct(time.Now())
	p.modelStart = 20 * time.Millisecond
	ctx := context.Background()
	md := model(product.SharedNamespace, "nouveau", "qwen2.5-7b-instruct-awq", "", 0, v1alpha1.GPUSpec{Fraction: "0.5"})
	md.Spec.Autoscaling.MinReplicas, md.Spec.Autoscaling.MaxReplicas = 2, 3
	if err := p.ApplyModelDeployment(ctx, md); err != nil {
		t.Fatal(err)
	}
	if m, _ := p.Model(product.SharedNamespace, "nouveau"); m.Status.Phase != "Pending" || m.Status.ReadyReplicas != 0 {
		t.Fatalf("just applied: phase %q, %d ready; want Pending, 0", m.Status.Phase, m.Status.ReadyReplicas)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		m, _ := p.Model(product.SharedNamespace, "nouveau")
		if m.Status.Phase == "Running" && m.Status.ReadyReplicas == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("phase %q, %d ready; want Running, 2", m.Status.Phase, m.Status.ReadyReplicas)
		}
		time.Sleep(5 * time.Millisecond)
	}

	gone := model(product.SharedNamespace, "retire", "qwen2.5-7b-instruct-awq", "", 0, v1alpha1.GPUSpec{})
	if err := p.ApplyModelDeployment(ctx, gone); err != nil {
		t.Fatal(err)
	}
	if err := p.DeleteModelDeployment(ctx, product.SharedNamespace, "retire"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * p.modelStart)
	if _, ok := p.Model(product.SharedNamespace, "retire"); ok {
		t.Fatal("a model deleted before it started came back")
	}
}

// A key is issued at once; one whose name starts with keyNotIssuedPrefix
// gets no Secret (the API answers 504 key_not_issued) and is NotReady; one
// whose name starts with slowKeyPrefix is issued after slowKey.
func TestSeed_keyIssuance(t *testing.T) {
	p := seedProduct(time.Now())
	p.slowKey = 50 * time.Millisecond
	ctx := context.Background()
	ns := product.TenantNamespace("equipe-a")
	create := func(name string) *v1alpha1.ApiKey {
		t.Helper()
		k := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Spec: v1alpha1.ApiKeySpec{Name: name}}
		if err := p.CreateKey(ctx, k); err != nil {
			t.Fatal(err)
		}
		return k
	}
	phase := func(name string) metav1.ConditionStatus {
		t.Helper()
		k, err := p.GetKey(ctx, "equipe-a", name)
		if err != nil {
			t.Fatal(err)
		}
		c := meta.FindStatusCondition(k.Status.Conditions, v1alpha1.ConditionReady)
		if c == nil {
			return ""
		}
		return c.Status
	}

	k := create("ci")
	if v, err := p.WaitOwnedKeySecret(ctx, ns, product.KeySecretName("ci"), k.UID, time.Second); err != nil || !strings.HasPrefix(string(v), "sk-dev-") {
		t.Fatalf("ordinary key: %q, %v", v, err)
	}
	if s := phase("ci"); s != metav1.ConditionTrue {
		t.Fatalf("ordinary key Ready %q, want True", s)
	}

	k = create(keyNotIssuedPrefix + "-1")
	if _, err := p.WaitOwnedKeySecret(ctx, ns, product.KeySecretName(k.Name), k.UID, time.Second); !errors.Is(err, product.ErrTimeout) {
		t.Fatalf("key not issued: %v, want ErrTimeout", err)
	}
	if s := phase(k.Name); s != metav1.ConditionFalse {
		t.Fatalf("key not issued: Ready %q, want False", s)
	}

	start := time.Now()
	k = create(slowKeyPrefix + "-1")
	if d := time.Since(start); d < p.slowKey {
		t.Fatalf("slow key issued after %s, want %s at least", d, p.slowKey)
	}
	if _, err := p.WaitOwnedKeySecret(ctx, ns, product.KeySecretName(k.Name), k.UID, time.Second); err != nil {
		t.Fatalf("slow key: %v", err)
	}
}

// A certificate and key found with wider modes (copied, or made by an older
// version) are tightened when reused: files 0600, directory 0700.
func TestCertificate_reuseTightensModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jazo-api-dev")
	first, _, err := loadOrCreateCert(dir, "127.0.0.1:8788")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{certFile, keyFile} {
		if err := os.Chmod(filepath.Join(dir, f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	again, _, err := loadOrCreateCert(dir, "127.0.0.1:8788")
	if err != nil || !again.Leaf.Equal(first.Leaf) {
		t.Fatalf("the kept certificate was not reused (%v)", err)
	}
	for name, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, certFile): 0o600, filepath.Join(dir, keyFile): 0o600} {
		st, err := os.Stat(name)
		if err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v, mode %v, want %v", name, err, st.Mode().Perm(), want)
		}
	}
}

// A new certificate written into an existing, wider directory tightens it.
func TestCertificate_writeTightensDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jazo-api-dev")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadOrCreateCert(dir, "127.0.0.1:8788"); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("%s: %v, mode %v, want 0700", dir, err, st.Mode().Perm())
	}
}

func TestCertificate_persisted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jazo-api-dev")
	first, _, err := loadOrCreateCert(dir, "127.0.0.1:8788")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{certFile, keyFile} {
		st, err := os.Stat(filepath.Join(dir, f))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v, mode %v, want 0600", f, err, st)
		}
	}
	again, _, err := loadOrCreateCert(dir, "127.0.0.1:8788")
	if err != nil || !again.Leaf.Equal(first.Leaf) {
		t.Fatalf("second start made a new certificate (%v)", err)
	}
	other, _, err := loadOrCreateCert(dir, "127.0.0.2:8788")
	if err != nil || other.Leaf.Equal(first.Leaf) || !other.Leaf.IPAddresses[0].Equal([]byte{127, 0, 0, 2}) {
		t.Fatalf("another issuer address kept the old certificate (%v)", err)
	}
	// An expired certificate is replaced.
	old, _, err := selfSigned("127.0.0.2:8788", time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCert(dir, old); err != nil {
		t.Fatal(err)
	}
	fresh, pool, err := loadOrCreateCert(dir, "127.0.0.2:8788")
	if err != nil || fresh.Leaf.Equal(old.Leaf) || time.Until(fresh.Leaf.NotAfter) < 24*time.Hour {
		t.Fatalf("expired certificate kept (%v)", err)
	}
	if _, err := fresh.Leaf.Verify(x509.VerifyOptions{Roots: pool}); err != nil {
		t.Fatalf("pool does not trust the certificate: %v", err)
	}
}

// The fake Grafana of the issuer address answers the six views of
// platform-core, framed by the console origin only, and 404 for anything
// else; never an X-Frame-Options.
func TestFakeGrafana_views(t *testing.T) {
	_, srv := testDev(t)
	for _, uid := range []string{"jazo-platform-health", "jazo-gpu-capacity", "jazo-usage", "jazo-costs", "jazo-models", "jazo-compliance-audit"} {
		resp, err := http.Get(srv.URL + "/grafana/d/" + uid + "?kiosk")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		csp := resp.Header.Get("Content-Security-Policy")
		if resp.StatusCode != http.StatusOK || !strings.Contains(csp, "frame-ancestors "+testConsole+";") || !strings.Contains(csp, "default-src 'none'") {
			t.Errorf("%s: %d CSP %q, want 200 framed by %s only", uid, resp.StatusCode, csp, testConsole)
		}
		if resp.Header.Get("X-Frame-Options") != "" {
			t.Errorf("%s: X-Frame-Options %q", uid, resp.Header.Get("X-Frame-Options"))
		}
		if !strings.Contains(string(body), uid) || !strings.Contains(string(body), `lang="fr"`) {
			t.Errorf("%s: page lacks the uid: %.200s", uid, body)
		}
	}
	if !strings.Contains(get(t, srv.URL+"/grafana/d/jazo-costs"), "Coûts (FinOps)") {
		t.Error("jazo-costs: page lacks the title of the view")
	}
	for _, p := range []string{"/grafana/d/inconnue", "/grafana/d/", "/grafana/", "/grafana/login"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, resp.StatusCode)
		}
	}
}

func get(t *testing.T, u string) string {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}
