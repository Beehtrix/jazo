// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package main

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"

	platform "jazo.ai/platform"
)

// dashboardsDir holds the six Grafana views of platform-core.
const dashboardsDir = "platform-core/components/monitoring/dashboards"

// grafanaViews reads the uid and the title of each view of platform-core,
// the ones the console frames.
func grafanaViews() (map[string]string, error) {
	entries, err := fs.ReadDir(platform.PlatformCore, dashboardsDir)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range entries {
		if path.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := fs.ReadFile(platform.PlatformCore, dashboardsDir+"/"+e.Name())
		if err != nil {
			return nil, err
		}
		var d struct{ UID, Title string }
		if err := json.Unmarshal(raw, &d); err != nil || d.UID == "" {
			return nil, fmt.Errorf("vue %s illisible : %v", e.Name(), err)
		}
		out[d.UID] = d.Title
	}
	return out, nil
}

var grafanaTmpl = template.Must(template.New("grafana").Parse(`<!DOCTYPE html>
<html lang="fr">
<head><meta charset="utf-8"><title>{{.Title}} — Grafana factice</title></head>
<body>
<main>
<h1>{{.Title}}</h1>
<p>Grafana factice de jazo-api-dev : la vue <code>{{.UID}}</code> n'a ici ni panneau ni donnée. Sur un cluster, c'est Grafana qui sert cette page.</p>
</main>
</body>
</html>
`))

// serveGrafana answers GET /grafana/d/{uid} on the issuer address, the
// address the console gets as grafanaUrl: a page per view of platform-core,
// that only the console origin may frame (as the route of Grafana on a
// cluster, D38), 404 for anything else. Development only, never shipped.
func (d *devServer) serveGrafana(views map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid := r.PathValue("uid")
		title, ok := views[uid]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", strings.Join([]string{
			"default-src 'none'", "frame-ancestors " + d.console, "base-uri 'none'", "form-action 'none'",
		}, "; ")+";")
		h.Set("X-Content-Type-Options", "nosniff")
		_ = grafanaTmpl.Execute(w, struct{ UID, Title string }{uid, title})
	}
}
