// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package ui_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"jazo.ai/platform/internal/api"
	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/api/ui"
)

var testConfig = ui.Config{
	Issuer:     "https://auth.example.test:8443/realms/jazo",
	ClientID:   "jazo-console",
	GrafanaURL: "https://grafana.example.test:8443",
	Version:    "v1.2.3",
}

const (
	indexHTML    = `<!DOCTYPE html><html lang="fr"><head><script src="/_next/static/chunks/a.js" async=""></script></head><body><h1>Accueil</h1><script>self.__next_f=[1]</script></body></html>`
	tenantsHTML  = `<!DOCTYPE html><html lang="fr"><body><h1>Locataires</h1><script>self.__next_f=[2]</script></body></html>`
	notFoundHTML = `<!DOCTYPE html><html lang="fr"><body><h1>Page introuvable</h1><script>self.__next_f=[404]</script></body></html>`
)

func testFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                 {Data: []byte(indexHTML)},
		"locataires/index.html":      {Data: []byte(tenantsHTML)},
		"404.html":                   {Data: []byte(notFoundHTML)},
		"index.txt":                  {Data: []byte("0:rsc")},
		"_next/static/chunks/a.js":   {Data: []byte("console.log(1)")},
		"_next/static/chunks/b.css":  {Data: []byte("body{}")},
		"_next/static/build/_ssg.js": {Data: []byte("self.__SSG=1")},
	}
}

func newHandler(t *testing.T, fsys fs.FS) http.Handler {
	t.Helper()
	h, err := ui.Handler(fsys, testConfig)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	return h
}

func get(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestHandler_servesIndexAndNestedRoute(t *testing.T) {
	h := newHandler(t, testFS())
	for target, want := range map[string]string{"/": indexHTML, "/locataires/": tenantsHTML, "/index.html": indexHTML} {
		rec := get(t, h, http.MethodGet, target)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d, want 200", target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("%s: Content-Type %q, want text/html; charset=utf-8", target, ct)
		}
		if rec.Body.String() != want {
			t.Errorf("%s: body %q, want %q", target, rec.Body.String(), want)
		}
	}
	// trailingSlash: a page asked without its slash is redirected to it,
	// query kept.
	rec := get(t, h, http.MethodGet, "/locataires?nom=a")
	if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/locataires/?nom=a" {
		t.Errorf("/locataires: %d Location %q, want 308 /locataires/?nom=a", rec.Code, rec.Header().Get("Location"))
	}
	// HEAD: same headers, no body.
	rec = get(t, h, http.MethodHead, "/")
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("Content-Security-Policy") == "" {
		t.Errorf("HEAD /: %d, body %d bytes, CSP %q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Security-Policy"))
	}
}

func TestHandler_unknownPathIs404Page(t *testing.T) {
	h := newHandler(t, testFS())
	for _, target := range []string{"/nope", "/nope/", "/_next/static/chunks/none.js", "/locataires/x/", "/.gitkeep"} {
		rec := get(t, h, http.MethodGet, target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("%s: Content-Type %q", target, ct)
		}
		if rec.Body.String() != notFoundHTML {
			t.Errorf("%s: body %q, want 404.html", target, rec.Body.String())
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, hashOf(`self.__next_f=[404]`)) {
			t.Errorf("%s: CSP %q lacks the hash of the inline script of 404.html", target, csp)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control %q, want no-store (a page)", target, cc)
		}
	}
	// Without 404.html, a plain 404 still answers.
	fsys := testFS()
	delete(fsys, "404.html")
	if rec := get(t, newHandler(t, fsys), http.MethodGet, "/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("without 404.html: status %d, want 404", rec.Code)
	}
}

func TestHandler_onlyGetAndHead(t *testing.T) {
	h := newHandler(t, testFS())
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		for _, target := range []string{"/", "/console-config.json", "/nope"} {
			rec := get(t, h, m, target)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: status %d, want 405", m, target, rec.Code)
			}
			if a := rec.Header().Get("Allow"); a != "GET, HEAD" {
				t.Errorf("%s %s: Allow %q, want GET, HEAD", m, target, a)
			}
		}
	}
}

func TestHandler_noTraversal(t *testing.T) {
	// A real directory: a file next to the export must never be served.
	dir := t.TempDir()
	dist := filepath.Join(dir, "dist")
	for name, data := range map[string]string{
		filepath.Join(dir, "embed.go"):                 "SECRET-OUTSIDE",
		filepath.Join(dir, "x"):                        "SECRET-OUTSIDE",
		filepath.Join(dist, "index.html"):              indexHTML,
		filepath.Join(dist, "404.html"):                notFoundHTML,
		filepath.Join(dist, "_next", "static", "a.js"): "a",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := newHandler(t, os.DirFS(dist))
	for _, target := range []string{
		"/../embed.go", "/%2e%2e/x", "/_next/../../x", "/_next/%2e%2e/%2e%2e/x", "/./index.html",
		"//x", "/_next//static/a.js", "/..%2fx", "/%5c..%5cx", "/index.html%00",
	} {
		rec := get(t, h, http.MethodGet, target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", target, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "SECRET") {
			t.Errorf("%s: served a file outside the export", target)
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Errorf("%s: redirected to %q", target, loc)
		}
	}
}

func TestHandler_cacheHeaders(t *testing.T) {
	h := newHandler(t, testFS())
	for target, want := range map[string]string{
		// The pages and the configuration: no-store (final review I1).
		"/":                      "no-store",
		"/locataires/":           "no-store",
		"/locataires/index.html": "no-store",
		"/console-config.json":   "no-store",
		// The other files of the export hold no data of the person.
		"/index.txt":                  "no-cache",
		"/_next/static/chunks/a.js":   "public, max-age=31536000, immutable",
		"/_next/static/chunks/b.css":  "public, max-age=31536000, immutable",
		"/_next/static/build/_ssg.js": "public, max-age=31536000, immutable",
	} {
		rec := get(t, h, http.MethodGet, target)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", target, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != want {
			t.Errorf("%s: Cache-Control %q, want %q", target, cc, want)
		}
	}
	for target, want := range map[string]string{
		"/_next/static/chunks/a.js":  "text/javascript; charset=utf-8",
		"/_next/static/chunks/b.css": "text/css; charset=utf-8",
		"/index.txt":                 "text/plain; charset=utf-8",
		"/console-config.json":       "application/json",
	} {
		if ct := get(t, h, http.MethodGet, target).Header().Get("Content-Type"); ct != want {
			t.Errorf("%s: Content-Type %q, want %q", target, ct, want)
		}
	}
}

func TestHandler_config(t *testing.T) {
	// A console-config.json in the export is ignored: the handler writes it
	// from its Config.
	fsys := testFS()
	fsys["console-config.json"] = &fstest.MapFile{Data: []byte(`{"issuer":"https://evil.test"}`)}
	rec := get(t, newHandler(t, fsys), http.MethodGet, "/console-config.json")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	want := map[string]any{
		"issuer":     "https://auth.example.test:8443/realms/jazo",
		"clientId":   "jazo-console",
		"grafanaUrl": "https://grafana.example.test:8443",
		"version":    "v1.2.3",
	}
	if len(got) != len(want) {
		t.Errorf("config %v, want exactly the keys of %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("config[%q] = %v, want %v", k, got[k], v)
		}
	}
}

// TestServer_apiUnchangedWithUI: with the console, /api/v1 and /healthz answer
// as in J3b and never reach the console handler.
func TestServer_apiUnchangedWithUI(t *testing.T) {
	h := api.NewHandler(api.Options{Verifier: auth.DenyAll, UI: newHandler(t, testFS())})
	for _, target := range []string{"/api/v1/x", "/api/v1/me", "/api/v1", "/api/v1/"} {
		for _, m := range []string{http.MethodGet, http.MethodPost} {
			rec := get(t, h, m, target)
			if rec.Code != http.StatusUnauthorized || rec.Header().Get("Content-Type") != "application/json" {
				t.Errorf("%s %s: %d %q %q, want 401 JSON", m, target, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
			}
			if rec.Header().Get("Content-Security-Policy") != "" {
				t.Errorf("%s %s: answered by the console handler", m, target)
			}
		}
	}
	rec := get(t, h, http.MethodGet, "/healthz")
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" || rec.Header().Get("Content-Security-Policy") != "" {
		t.Errorf("/healthz: %d %q", rec.Code, rec.Body.String())
	}
	rec = get(t, h, http.MethodGet, "/")
	if rec.Code != http.StatusOK || rec.Body.String() != indexHTML {
		t.Errorf("/: %d %q, want the console", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("/: Cache-Control %q, want no-store", rec.Header().Get("Cache-Control"))
	}
}

type anyTokenVerifier struct{}

func (anyTokenVerifier) Verify(context.Context, string) (auth.Identity, error) {
	return auth.Identity{Subject: "s", PlatformAdmin: true}, nil
}

// TestServer_apiUnchangedWithUI_fullStack: through api.NewHandler, an
// authenticated unknown route under /api/v1 answers the same bytes with and
// without the console, and trap paths never reach a file outside the export
// nor an API handler.
func TestServer_apiUnchangedWithUI_fullStack(t *testing.T) {
	bearer := func(target string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Header.Set("Authorization", "Bearer a.b.c")
		return r
	}
	without := api.NewHandler(api.Options{Verifier: anyTokenVerifier{}})
	with := api.NewHandler(api.Options{Verifier: anyTokenVerifier{}, UI: newHandler(t, testFS())})
	for _, target := range []string{"/api/v1/nope", "/api/v1/tenants/x/nope"} {
		a, b := httptest.NewRecorder(), httptest.NewRecorder()
		without.ServeHTTP(a, bearer(target))
		with.ServeHTTP(b, bearer(target))
		if b.Code != http.StatusNotFound || b.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %q, want the JSON 404", target, b.Code, b.Header().Get("Content-Type"))
		}
		if a.Code != b.Code || a.Body.String() != b.Body.String() {
			t.Errorf("%s: with the console %d %q, without %d %q", target, b.Code, b.Body.String(), a.Code, a.Body.String())
		}
		if b.Header().Get("Content-Security-Policy") != "" {
			t.Errorf("%s: answered by the console handler", target)
		}
	}

	// A real directory, a secret next to the export.
	dir := t.TempDir()
	dist := filepath.Join(dir, "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		filepath.Join(dir, "x"):           "SECRET-OUTSIDE",
		filepath.Join(dist, "index.html"): indexHTML,
		filepath.Join(dist, "404.html"):   notFoundHTML,
	} {
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := api.NewHandler(api.Options{Verifier: anyTokenVerifier{}, UI: newHandler(t, os.DirFS(dist))})
	for _, target := range []string{"/../x", "//x", "/api/v1/../x", "/api/v1/../../x", "//evil.test/x"} {
		for _, r := range []*http.Request{httptest.NewRequest(http.MethodGet, target, nil), bearer(target)} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if strings.Contains(rec.Body.String(), "SECRET") {
				t.Errorf("%s: served a file outside the export", target)
			}
			switch rec.Code {
			case http.StatusMovedPermanently, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
				loc := rec.Header().Get("Location")
				if !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") || strings.Contains(loc, "..") {
					t.Errorf("%s: redirected to %q, want a clean same-origin path", target, loc)
				}
			case http.StatusNotFound:
				if rec.Body.String() != notFoundHTML {
					t.Errorf("%s: 404 %q, want the console 404 page", target, rec.Body.String())
				}
			default:
				t.Errorf("%s: status %d %q, want a same-origin redirect or the console 404", target, rec.Code, rec.Body.String())
			}
		}
	}
}

// brokenFS serves its files as plain fs.File (no io.ReadSeeker); once
// *failing is set (after the handler read the export at start), reading
// "_next/static/broken.js" fails.
type brokenFS struct {
	fstest.MapFS
	failing *bool
}

type plainFile struct {
	fs.File
	fail bool
}

func (f plainFile) Read(b []byte) (int, error) {
	if f.fail {
		return 0, errors.New("disk error")
	}
	return f.File.Read(b)
}

func (b brokenFS) Open(name string) (fs.File, error) {
	f, err := b.MapFS.Open(name)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err == nil && st.IsDir() {
		return f, nil
	}
	return plainFile{File: f, fail: *b.failing && name == "_next/static/broken.js"}, nil
}

func TestHandler_notSeekableFiles(t *testing.T) {
	fsys := testFS()
	fsys["_next/static/broken.js"] = &fstest.MapFile{Data: []byte("x")}
	failing := false
	h := newHandler(t, brokenFS{fsys, &failing})
	failing = true
	rec := get(t, h, http.MethodGet, "/_next/static/chunks/a.js")
	if rec.Code != http.StatusOK || rec.Body.String() != "console.log(1)" {
		t.Errorf("plain file: %d %q", rec.Code, rec.Body.String())
	}
	rec = get(t, h, http.MethodGet, "/_next/static/broken.js")
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("unreadable file: status %d, want 500", rec.Code)
	}
	for _, name := range []string{"Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options", "Cross-Origin-Opener-Policy", "Cache-Control"} {
		if rec.Header().Get(name) == "" {
			t.Errorf("unreadable file: no %s", name)
		}
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("unreadable file: Cache-Control %q, want no-cache (an error is never cached as immutable)", cc)
	}
}

func TestHandler_etag(t *testing.T) {
	h := newHandler(t, testFS())
	etag := regexp.MustCompile(`^"[0-9a-f]{32}"$`)
	seen := map[string]string{}
	for _, target := range []string{"/", "/locataires/", "/_next/static/chunks/a.js", "/index.txt", "/console-config.json"} {
		rec := get(t, h, http.MethodGet, target)
		tag := rec.Header().Get("ETag")
		if rec.Code != http.StatusOK || !etag.MatchString(tag) {
			t.Errorf("%s: %d ETag %q, want 200 with a strong ETag", target, rec.Code, tag)
			continue
		}
		if other, dup := seen[tag]; dup {
			t.Errorf("%s and %s share the ETag %s", target, other, tag)
		}
		seen[tag] = target
		cache := rec.Header().Get("Cache-Control")

		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("If-None-Match", tag)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotModified || rr.Body.Len() != 0 {
			t.Errorf("%s: If-None-Match %s: %d, %d bytes, want 304 without body", target, tag, rr.Code, rr.Body.Len())
		}
		if rr.Header().Get("Content-Security-Policy") == "" || rr.Header().Get("Cross-Origin-Opener-Policy") == "" || rr.Header().Get("Cache-Control") != cache {
			t.Errorf("%s: 304 lacks the security headers or changes Cache-Control: %v", target, rr.Header())
		}

		req.Header.Set("If-None-Match", `"0123456789abcdef0123456789abcdef"`)
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Errorf("%s: stale If-None-Match: %d, want 200", target, rr.Code)
		}
	}
	if tag := get(t, h, http.MethodGet, "/nope").Header().Get("ETag"); tag != "" {
		t.Errorf("404 page carries the ETag %q", tag)
	}
}

// TestEmbedded_sizeBudget: the embedded export stays under 8 MiB, not
// compressed (skipped on a checkout where the console was never built).
func TestEmbedded_sizeBudget(t *testing.T) {
	fsys, ok := ui.Embedded()
	if !ok {
		t.Skip("console not embedded: run make console-build")
	}
	const budget = 8 << 20
	var total int64
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasSuffix(p, ".map") {
			t.Errorf("%s: source map shipped", p)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("embedded console: %d bytes", total)
	if total > budget {
		t.Errorf("embedded console is %d bytes, budget %d", total, budget)
	}
}

// TestEmbedded_strictCSPHolds: the real export needs nothing the policy does
// not allow (no inline style, no remote address) and its pages are served.
func TestEmbedded_strictCSPHolds(t *testing.T) {
	fsys, ok := ui.Embedded()
	if !ok {
		t.Skip("console not embedded: run make console-build")
	}
	h := newHandler(t, fsys)
	pages := 0
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".html") {
			return err
		}
		pages++
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		// An XML namespace names no host to contact.
		s := strings.ReplaceAll(strings.ToLower(string(data)), "http://www.w3.org/", "")
		for _, bad := range []string{"<style", " style=", "https://", "http://"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q: the CSP would block it or it names another host", p, bad)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if pages == 0 {
		t.Fatal("no HTML page embedded")
	}
	for _, target := range []string{"/", "/nope"} {
		rec := get(t, h, http.MethodGet, target)
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "'sha256-") {
			t.Errorf("%s: CSP %q has no script hash", target, csp)
		}
	}
}
