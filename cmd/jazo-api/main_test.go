// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"jazo.ai/platform/internal/api/ui"
)

var testUIConfig = ui.Config{
	Issuer:     "https://auth.example.test/realms/jazo",
	ClientID:   "jazo-console",
	GrafanaURL: "https://grafana.example.test",
	Version:    "test",
}

// Without an embedded console, jazo-api starts and serves the API only.
func TestConsoleHandler_notEmbedded(t *testing.T) {
	bad := testUIConfig
	bad.GrafanaURL = ""
	h, err := consoleHandler(nil, false, bad)
	if err != nil || h != nil {
		t.Fatalf("got %v, %v; want nil, nil", h, err)
	}
}

func TestConsoleHandler_embedded(t *testing.T) {
	fsys := fstest.MapFS{"index.html": {Data: []byte("<html><body>console</body></html>")}}
	h, err := consoleHandler(fsys, true, testUIConfig)
	if err != nil || h == nil {
		t.Fatalf("got %v, %v", h, err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("GET /: %d", rec.Code)
	}
	// A bad --grafana-url stops the start.
	bad := testUIConfig
	bad.GrafanaURL = "http://grafana.example.test"
	if _, err := consoleHandler(fsys, true, bad); err == nil {
		t.Error("http Grafana URL accepted")
	}
}
