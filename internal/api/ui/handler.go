// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package ui serves the console (removable API/console part, ADR 0012): the static export of
// Next.js embedded in jazo-api, with its security headers, and the public
// configuration the browser reads first (/console-config.json).
package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// Config is the public configuration of the console (D39): addresses and the
// version only, never a secret.
type Config struct {
	// Issuer is the URL of the Keycloak realm (--issuer-url).
	Issuer string
	// ClientID is the public client of the console (--authorized-party).
	ClientID string
	// GrafanaURL is the address of Grafana, framed by the console.
	GrafanaURL string
	// Version is the version of jazo-api.
	Version string
}

const (
	configPath   = "console-config.json"
	notFoundPage = "404.html"
	cacheRevalid = "no-cache"
	// cacheNoStore is for the pages and the configuration (final review
	// I1): a page left at the sign-out is kept by no cache, and most
	// browsers then keep it out of their back/forward cache too.
	cacheNoStore   = "no-store"
	cacheImmutable = "public, max-age=31536000, immutable"
	// staticPrefix holds the content-addressed files of the export.
	staticPrefix = "_next/static/"
)

// contentTypes are the types of the files of the export; anything else is
// served as application/octet-stream (and nosniff keeps it so).
var contentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".json":  "application/json",
	".txt":   "text/plain; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".ico":   "image/x-icon",
	".webp":  "image/webp",
	".woff2": "font/woff2",
}

// entry is a servable file of the export and its response headers.
type entry struct {
	contentType, cache, csp, etag string
}

// etagOf is the strong validator of a content: its SHA-256, quoted, cut to
// 128 bits.
func etagOf(content []byte) string {
	sum := sha256.Sum256(content)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

type handler struct {
	fsys     fs.FS
	files    map[string]entry
	baseCSP  string
	config   []byte
	confETag string
	notFound []byte
	notCSP   string
}

// Handler serves fsys (the export, index.html at its root) and the public
// configuration. Issuer and GrafanaURL must be https URLs: their origins are
// written into the Content-Security-Policy. The hashes of the inline scripts
// are computed here, once, for each page.
func Handler(fsys fs.FS, cfg Config) (http.Handler, error) {
	keycloak, err := httpsOrigin(cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("adresse de l'émetteur : %w", err)
	}
	grafana, err := httpsOrigin(cfg.GrafanaURL)
	if err != nil {
		return nil, fmt.Errorf("adresse de Grafana : %w", err)
	}
	if cfg.ClientID == "" {
		return nil, errors.New("client de la console vide")
	}
	conf, err := json.Marshal(struct {
		Issuer     string `json:"issuer"`
		ClientID   string `json:"clientId"`
		GrafanaURL string `json:"grafanaUrl"`
		Version    string `json:"version"`
	}{cfg.Issuer, cfg.ClientID, cfg.GrafanaURL, cfg.Version})
	if err != nil {
		return nil, err
	}
	h := &handler{fsys: fsys, files: map[string]entry{}, baseCSP: policy(nil, keycloak, grafana), config: conf, confETag: etagOf(conf)}
	h.notCSP = h.baseCSP
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), ".") && p != "." {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || p == configPath {
			return nil
		}
		e := entry{contentType: "application/octet-stream", cache: cacheRevalid, csp: h.baseCSP}
		if ct, ok := contentTypes[path.Ext(p)]; ok {
			e.contentType = ct
		}
		switch {
		case strings.HasPrefix(p, staticPrefix):
			e.cache = cacheImmutable
		case path.Ext(p) == ".html":
			e.cache = cacheNoStore
		}
		// Each file is read once, here: its ETag, and for a page the
		// hashes of its inline scripts.
		content, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		e.etag = etagOf(content)
		if path.Ext(p) == ".html" {
			hashes, err := inlineScriptHashes(content)
			if err != nil {
				return fmt.Errorf("%s : %w", p, err)
			}
			e.csp = policy(hashes, keycloak, grafana)
			if p == notFoundPage {
				h.notFound, h.notCSP = content, e.csp
			}
		}
		h.files[p] = e
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("export de la console : %w", err)
	}
	return h, nil
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.headers(w, h.baseCSP, cacheRevalid, "text/plain; charset=utf-8")
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = io.WriteString(w, "Méthode non autorisée.\n")
		return
	}
	name, dir, ok := resolve(r.URL.Path)
	if !ok {
		h.writeNotFound(w, r)
		return
	}
	if name == configPath {
		h.headers(w, h.baseCSP, cacheNoStore, "application/json")
		w.Header().Set("ETag", h.confETag)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(h.config))
		return
	}
	e, found := h.files[name]
	if !found {
		// trailingSlash: true. A page asked without its slash moves to it.
		if _, page := h.files[name+"/index.html"]; page && !dir {
			target := r.URL.EscapedPath() + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			h.headers(w, h.baseCSP, cacheRevalid, "")
			http.Redirect(w, r, target, http.StatusPermanentRedirect)
			return
		}
		h.writeNotFound(w, r)
		return
	}
	f, err := h.fsys.Open(name)
	if err != nil {
		h.writeNotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		data, err := io.ReadAll(f)
		if err != nil {
			// Never cached, never immutable: the next request reads again.
			h.headers(w, h.baseCSP, cacheRevalid, "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "Lecture impossible.\n")
			return
		}
		rs = bytes.NewReader(data)
	}
	h.headers(w, e.csp, e.cache, e.contentType)
	// ServeContent answers 304 to a matching If-None-Match, the headers
	// above kept.
	w.Header().Set("ETag", e.etag)
	http.ServeContent(w, r, "", time.Time{}, rs)
}

// resolve maps a request path to a file of the export: "/" and any path
// ending in "/" name its index.html. A path with a dot segment, an empty
// segment, a backslash or a NUL is refused (it is never cleaned into another
// file), so nothing outside the export is reachable.
func resolve(p string) (name string, dir, ok bool) {
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00") {
		return "", false, false
	}
	name = p[1:]
	if name == "" || strings.HasSuffix(name, "/") {
		dir = true
		name += "index.html"
	}
	if !fs.ValidPath(name) {
		return "", false, false
	}
	for _, seg := range strings.Split(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return "", false, false
		}
	}
	return name, dir, true
}

func (h *handler) writeNotFound(w http.ResponseWriter, r *http.Request) {
	if h.notFound == nil {
		h.headers(w, h.baseCSP, cacheRevalid, "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "Page introuvable.\n")
		return
	}
	h.headers(w, h.notCSP, cacheNoStore, contentTypes[".html"])
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		_, _ = w.Write(h.notFound)
	}
}

// headers sets the security headers of every answer of the console (D37).
func (h *handler) headers(w http.ResponseWriter, csp, cache, contentType string) {
	hd := w.Header()
	hd.Set("Content-Security-Policy", csp)
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cross-Origin-Opener-Policy", "same-origin")
	hd.Set("Cache-Control", cache)
	if contentType != "" {
		hd.Set("Content-Type", contentType)
	}
}
