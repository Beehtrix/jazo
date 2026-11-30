// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package main

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestVarsFromEnv_keepsJazoPrefixOnly(t *testing.T) {
	got := varsFromEnv([]string{
		"JAZO_ALLOW_INTERNET=true",
		"JAZO_DOMAIN=127.0.0.1.sslip.io",
		"JAZO_EMPTY=",
		"JAZO_URL=http://a/?b=c",
		"PATH=/usr/bin",
		"KUBERNETES_SERVICE_HOST=10.43.0.1",
		"JAZOX=1",
		"malformed",
	})
	want := map[string]string{
		"JAZO_ALLOW_INTERNET": "true",
		"JAZO_DOMAIN":         "127.0.0.1.sslip.io",
		"JAZO_EMPTY":          "",
		"JAZO_URL":            "http://a/?b=c",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("varsFromEnv = %v, want %v", got, want)
	}
}

func TestVarsFromEnv_empty(t *testing.T) {
	if got := varsFromEnv(nil); got == nil || len(got) != 0 {
		t.Fatalf("varsFromEnv(nil) = %#v, want an empty non-nil map", got)
	}
}

func TestOptionalSecret(t *testing.T) {
	dir := t.TempDir()
	if s, err := optionalSecret(""); s != "" || err != nil {
		t.Errorf("empty path: %q, %v", s, err)
	}
	if s, err := optionalSecret(dir + "/missing"); s != "" || err != nil {
		t.Errorf("missing file: %q, %v", s, err)
	}
	p := dir + "/token"
	if err := os.WriteFile(p, []byte("jzmcp-x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := optionalSecret(p); s != "jzmcp-x" || err != nil {
		t.Errorf("token file: %q, %v", s, err)
	}
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := optionalSecret(p); err == nil {
		t.Error("an empty token file must be an error")
	}
}

func TestOptions_simulatedGPUShareRange(t *testing.T) {
	base := flags{litellmURL: "http://l", keycloakURL: "http://k", prometheusURL: "http://p", keycloakAdminDir: t.TempDir(),
		defaultRuntime: "llamacpp"}
	for _, v := range []float64{-0.5, 1.5} {
		f := base
		f.simulatedGPUShare = v
		if _, err := options(f); err == nil || !strings.Contains(err.Error(), "--simulated-gpu-share") {
			t.Errorf("--simulated-gpu-share=%v: err = %v, want a range error", v, err)
		}
	}
}

func TestOptions_apiServiceAccountMustBeNamespaceSlashName(t *testing.T) {
	base := flags{litellmURL: "http://l", keycloakURL: "http://k", prometheusURL: "http://p", keycloakAdminDir: t.TempDir(),
		defaultRuntime: "llamacpp"}
	for _, v := range []string{"jazo-api", "a/b/c", "/x", "Jazo/api"} {
		f := base
		f.apiServiceAccount = v
		if _, err := options(f); err == nil || !strings.Contains(err.Error(), "--api-service-account") {
			t.Errorf("--api-service-account=%q: err = %v, want a refusal", v, err)
		}
	}
}
