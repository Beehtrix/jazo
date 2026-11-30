// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package ui_test

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"jazo.ai/platform/internal/api/ui"
)

func hashOf(script string) string {
	sum := sha256.Sum256([]byte(script))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// directives splits a Content-Security-Policy header into its directives.
func directives(t *testing.T, csp string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, d := range strings.Split(csp, ";") {
		f := strings.Fields(d)
		if len(f) == 0 {
			continue
		}
		if _, dup := out[f[0]]; dup {
			t.Errorf("directive %s repeated in %q", f[0], csp)
		}
		out[f[0]] = f[1:]
	}
	return out
}

func TestCSP_hashesEveryInlineScript(t *testing.T) {
	const (
		a1 = `self.__next_f=self.__next_f||[];self.__next_f.push([0])`
		a2 = "\n  window.x = \"</scr\" + \"ipt>\";\n"
		a3 = `(globalThis["TURBOPACK"]||[]).push({"otherChunks":["a.js"]})`
		b1 = `self.__next_f.push([1,"page b"])`
	)
	pageA := `<!DOCTYPE html><html><head>` +
		`<script src="/_next/static/chunks/a.js" async=""></script>` +
		`<script>` + a1 + `</script>` +
		`<SCRIPT type="text/javascript">` + a2 + `</SCRIPT >` +
		`<script id="_R_" data-x="a>b">` + a3 + `</script>` +
		`</head><body><p>&lt;script&gt;not a script&lt;/script&gt;</p></body></html>`
	pageB := `<!DOCTYPE html><html><body><script>` + b1 + `</script><script src="/b.js"></script></body></html>`
	h := newHandler(t, fstest.MapFS{
		"index.html":   {Data: []byte(pageA)},
		"b/index.html": {Data: []byte(pageB)},
		"404.html":     {Data: []byte(`<html><body>introuvable</body></html>`)},
	})
	check := func(target string, want []string) {
		t.Helper()
		rec := get(t, h, http.MethodGet, target)
		src := directives(t, rec.Header().Get("Content-Security-Policy"))["script-src"]
		if len(src) == 0 || src[0] != "'self'" {
			t.Errorf("%s: script-src %v, want 'self' first", target, src)
		}
		got := []string{}
		for _, s := range src {
			if strings.HasPrefix(s, "'sha256-") {
				got = append(got, s)
			}
			if s == "'unsafe-inline'" || s == "'unsafe-eval'" || s == "'strict-dynamic'" || s == "'wasm-unsafe-eval'" {
				t.Errorf("%s: script-src carries %s", target, s)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: script hashes %v, want %v", target, got, want)
		}
	}
	check("/", []string{hashOf(a1), hashOf(a2), hashOf(a3)})
	check("/b/", []string{hashOf(b1)})
	check("/nope", nil)
	// Assets carry the policy without page hashes.
	check("/console-config.json", nil)
}

// TestCSP_hashEdgeCases pins how the edge cases of the HTML parser are
// hashed, against what a browser (scripting enabled) runs.
func TestCSP_hashEdgeCases(t *testing.T) {
	for name, c := range map[string]struct {
		page string
		want []string
	}{
		// The browser runs the file and ignores the text: nothing to hash.
		"src with text": {`<script src="/a.js">inline()</script>`, nil},
		// A data block is not run by the browser; its hash is added anyway
		// (harmless: it only allows a script with the page's own JSON text).
		"json data block": {`<script type="application/json">{"a":1}</script>`, []string{hashOf(`{"a":1}`)}},
		// A comment is not an element.
		"in a comment": {`<!-- <script>c()</script> -->`, nil},
		// Template content runs once cloned into the document: hashed.
		"in a template": {`<template><script>t()</script></template>`, []string{hashOf(`t()`)}},
		// With scripting enabled, the content of noscript is raw text.
		"in noscript": {`<noscript><script>n()</script></noscript>`, nil},
		// The browser normalises CR LF and lone CR to LF before hashing.
		"CR LF": {"<script>a();\r\nb();\r</script>", []string{hashOf("a();\nb();\n")}},
	} {
		h := newHandler(t, fstest.MapFS{"index.html": {Data: []byte(`<!DOCTYPE html><html><body>` + c.page + `</body></html>`)}})
		var got []string
		for _, s := range directives(t, get(t, h, http.MethodGet, "/").Header().Get("Content-Security-Policy"))["script-src"] {
			if strings.HasPrefix(s, "'sha256-") {
				got = append(got, s)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: hashes %v, want %v", name, got, c.want)
		}
	}
}

func TestCSP_directives(t *testing.T) {
	h := newHandler(t, testFS())
	for _, target := range []string{"/", "/nope", "/_next/static/chunks/a.js", "/console-config.json"} {
		rec := get(t, h, http.MethodGet, target)
		d := directives(t, rec.Header().Get("Content-Security-Policy"))
		want := map[string][]string{
			"default-src":     {"'none'"},
			"style-src":       {"'self'"},
			"img-src":         {"'self'", "data:"},
			"font-src":        {"'self'"},
			"connect-src":     {"'self'", "https://auth.example.test:8443"},
			"frame-src":       {"https://grafana.example.test:8443", "https://auth.example.test:8443"},
			"frame-ancestors": {"'none'"},
			"base-uri":        {"'none'"},
			"form-action":     {"'none'"},
		}
		for name, v := range want {
			if !slices.Equal(d[name], v) {
				t.Errorf("%s: %s %v, want %v", target, name, d[name], v)
			}
		}
		if len(d) != len(want)+1 {
			t.Errorf("%s: directives %v, want those of D37 and script-src only", target, d)
		}
		for name, v := range map[string]string{
			"Referrer-Policy":            "no-referrer",
			"X-Content-Type-Options":     "nosniff",
			"Cross-Origin-Opener-Policy": "same-origin",
		} {
			if got := rec.Header().Get(name); got != v {
				t.Errorf("%s: %s %q, want %q", target, name, got, v)
			}
		}
	}
	// The origin only: neither the path of the issuer nor a default port is
	// rewritten.
	cfg := testConfig
	cfg.Issuer = "https://Auth.Example.test/realms/jazo/"
	cfg.GrafanaURL = "https://grafana.example.test/d/x?y=1"
	hh, err := ui.Handler(testFS(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d := directives(t, get(t, hh, http.MethodGet, "/").Header().Get("Content-Security-Policy"))
	if !slices.Equal(d["connect-src"], []string{"'self'", "https://auth.example.test"}) ||
		!slices.Equal(d["frame-src"], []string{"https://grafana.example.test", "https://auth.example.test"}) {
		t.Errorf("connect-src %v, frame-src %v: want the origins only", d["connect-src"], d["frame-src"])
	}
}

func TestCSP_refusesBadOrigin(t *testing.T) {
	for _, bad := range []string{
		"",
		"auth.example.test",
		"http://auth.example.test",
		"https://",
		"https:///realms/jazo",
		"https://auth.example.test;script-src *",
		"https://auth.example.test 'unsafe-inline'",
		"https://auth example.test",
		"https://auth.example.test\n",
		"https://auth.example.test,https://evil.test",
		"https://user:pw@auth.example.test",
		"https://auth.example.test'",
		"javascript:alert(1)",
		"https://*.example.test",
		"https://auth.example.test:99999",
	} {
		for _, field := range []string{"Issuer", "GrafanaURL"} {
			cfg := testConfig
			if field == "Issuer" {
				cfg.Issuer = bad
			} else {
				cfg.GrafanaURL = bad
			}
			if _, err := ui.Handler(testFS(), cfg); err == nil {
				t.Errorf("%s %q: accepted, want an error", field, bad)
			}
		}
	}
	cfg := testConfig
	cfg.ClientID = ""
	if _, err := ui.Handler(testFS(), cfg); err == nil {
		t.Error("empty ClientID: accepted, want an error")
	}
}
