// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package artifact

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
)

// authRegistry serves an in-memory registry that requires Basic
// nologin/s3cret, like a private cloud registry; it returns its host.
func authRegistry(t *testing.T) string {
	t.Helper()
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "nologin" || p != "s3cret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="jazo-test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reg.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func stagedTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := fstest.MapFS{"platform-core/clusters/cloud/kustomization.yaml": {Data: []byte("resources: []\n")}}
	if _, err := Stage(src, "platform-core", dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPush_withBasicAuth(t *testing.T) {
	host := authRegistry(t)
	ref := host + "/jazo-lab/jazo/platform-core:v0.1.0"
	m := Meta{Source: "jazo.ai/platform", Revision: "v0.1.0"}
	dir := stagedTree(t)
	if _, err := Push(context.Background(), dir, ref, m, nil); err == nil {
		t.Fatal("anonymous push accepted by a registry requiring authentication")
	}
	got, err := Push(context.Background(), dir, ref, m, &authn.Basic{Username: "nologin", Password: "s3cret"})
	if err != nil {
		t.Fatalf("Push with credentials: %v", err)
	}
	if !strings.HasPrefix(got, host+"/jazo-lab/jazo/platform-core@sha256:") {
		t.Errorf("Push = %q", got)
	}
}

func TestPing(t *testing.T) {
	host := authRegistry(t)
	repo := host + "/jazo-lab/jazo/platform-core"
	ctx := context.Background()
	if err := Ping(ctx, repo, &authn.Basic{Username: "nologin", Password: "s3cret"}); err != nil {
		t.Fatalf("Ping with valid credentials: %v", err)
	}
	err := Ping(ctx, repo, &authn.Basic{Username: "nologin", Password: "expired"})
	if err == nil {
		t.Fatal("Ping accepted refused credentials")
	}
	if strings.Contains(err.Error(), "expired") {
		t.Errorf("error leaks the password: %v", err)
	}
}

// TestCraneOptions_plainHTTPOnlyOnLoopback: a cloud registry is always
// reached over HTTPS, with or without credentials.
func TestCraneOptions_plainHTTPOnlyOnLoopback(t *testing.T) {
	auth := &authn.Basic{Username: "nologin", Password: "x"}
	for registry, want := range map[string]string{
		"rg.fr-par.scw.cloud":     "https",
		"registry.jazo.test":      "https",
		"harbor.example.com:5000": "https",
		"registry.local":          "https",
		"127.0.0.1:5111":          "http",
		"localhost:5111":          "http",
	} {
		for _, a := range []authn.Authenticator{nil, auth} {
			opts, err := CraneOptions(registry, a)
			if err != nil {
				t.Fatalf("%s: %v", registry, err)
			}
			o := crane.GetOptions(opts...)
			ref, err := name.ParseReference(registry+"/ns/jazo/platform-core:v1", o.Name...)
			if err != nil {
				t.Fatal(err)
			}
			if got := ref.Context().Scheme(); got != want {
				t.Errorf("%s (auth %v): scheme %s, want %s", registry, a != nil, got, want)
			}
		}
	}
}

// TestCraneOptions_refusesPrivateAddressOffLoopback: go-containerregistry
// would reach an RFC 1918 address over plain HTTP; it is refused instead.
func TestCraneOptions_refusesPrivateAddressOffLoopback(t *testing.T) {
	for _, registry := range []string{"10.0.0.5:5000", "192.168.1.10", "172.16.0.1:443"} {
		if _, err := CraneOptions(registry, nil); err == nil || !strings.Contains(err.Error(), "HTTP clair refusé") {
			t.Errorf("%s: err = %v", registry, err)
		}
		if err := Ping(context.Background(), registry+"/ns/jazo/platform-core", nil); err == nil || !strings.Contains(err.Error(), "HTTP clair refusé") {
			t.Errorf("Ping %s: err = %v", registry, err)
		}
		if _, err := Push(context.Background(), t.TempDir(), registry+"/ns/jazo/platform-core:v1", Meta{}, nil); err == nil || !strings.Contains(err.Error(), "HTTP clair refusé") {
			t.Errorf("Push %s: err = %v", registry, err)
		}
	}
	if err := RequireTLS("registry.local"); err != nil {
		t.Errorf("registry.local: %v", err)
	}
}
