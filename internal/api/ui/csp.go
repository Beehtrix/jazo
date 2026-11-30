// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// httpsOrigin returns the origin (https://host[:port], host in lower case) of
// raw, which must be an https URL without credentials. Anything that could
// change the meaning of a Content-Security-Policy header (space, ';', ',',
// quote, wildcard, control or non-ASCII character) is refused: the origin is
// written into the header as is.
func httpsOrigin(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("adresse vide")
	}
	for _, r := range raw {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune(`;,'"*\`, r) {
			return "", fmt.Errorf("%q : caractère %q refusé", raw, r)
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%q : %v", raw, err)
	}
	if u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Host == "" {
		return "", fmt.Errorf("%q : une URL https://hôte[:port] est attendue", raw)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" ||
		strings.HasPrefix(host, ".") || strings.HasPrefix(host, "-") {
		return "", fmt.Errorf("%q : nom d'hôte invalide", raw)
	}
	origin := "https://" + host
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%q : port invalide", raw)
		}
		origin += ":" + strconv.Itoa(n)
	}
	return origin, nil
}

// inlineScriptHashes returns the CSP sources ('sha256-…') of the inline
// scripts of an HTML page, sorted and without duplicates. The hash covers the
// text of each <script> element without src, as the browser's tokenizer
// delimits it (raw text, no entity decoding), after the newline normalisation
// of the HTML input stream; a <script src=…> is covered by 'self'.
func inlineScriptHashes(page []byte) ([]string, error) {
	z := html.NewTokenizer(bytes.NewReader(page))
	var out []string
	inline := false
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if err := z.Err(); !errors.Is(err, io.EOF) {
				return nil, err
			}
			slices.Sort(out)
			return slices.Compact(out), nil
		case html.StartTagToken:
			inline = false
			name, hasAttr := z.TagName()
			if string(name) != "script" {
				continue
			}
			inline = true
			for hasAttr {
				var key []byte
				key, _, hasAttr = z.TagAttr()
				if string(key) == "src" {
					inline = false
				}
			}
		case html.TextToken:
			if inline {
				out = append(out, hashSource(normalizeNewlines(z.Raw())))
				inline = false
			}
		default:
			if inline && tt == html.EndTagToken {
				// An empty inline script: its text is the empty string.
				out = append(out, hashSource(nil))
			}
			inline = false
		}
	}
}

func normalizeNewlines(b []byte) []byte {
	if !bytes.ContainsRune(b, '\r') {
		return b
	}
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(b, []byte("\r"), []byte("\n"))
}

func hashSource(script []byte) string {
	sum := sha256.Sum256(script)
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// policy is the Content-Security-Policy of a response (D37): nothing by
// default, the scripts of the console and the inline scripts of the page
// (by hash), its own styles, images and fonts, the API of its origin and
// Keycloak, and the frames of Grafana and Keycloak (the Grafana frame signs
// in through Keycloak).
func policy(hashes []string, keycloak, grafana string) string {
	script := "script-src 'self'"
	for _, h := range hashes {
		script += " " + h
	}
	frames := grafana
	if keycloak != grafana {
		frames += " " + keycloak
	}
	return strings.Join([]string{
		"default-src 'none'",
		script,
		"style-src 'self'",
		"img-src 'self' data:",
		"font-src 'self'",
		"connect-src 'self' " + keycloak,
		"frame-src " + frames,
		"frame-ancestors 'none'",
		"base-uri 'none'",
		"form-action 'none'",
	}, "; ")
}
