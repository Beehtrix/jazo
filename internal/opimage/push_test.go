// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package opimage

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/registry"
)

func TestPushToLocalRegistry(t *testing.T) {
	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	ref := host + "/jazo/operator:v0.1.0"

	img, err := Build(OperatorEntrypoint, []byte("operator"), "amd64", created)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Push(context.Background(), ref, img, nil)
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	want, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if got != host+"/jazo/operator@"+want.String() {
		t.Errorf("Push = %q, want %s/jazo/operator@%s", got, host, want)
	}

	remote, err := crane.Digest(ref, crane.Insecure)
	if err != nil {
		t.Fatalf("crane.Digest: %v", err)
	}
	if remote != want.String() {
		t.Errorf("registry digest = %s, want %s", remote, want)
	}
	if _, err := crane.Manifest(host+"/jazo/operator@"+want.String(), crane.Insecure); err != nil {
		t.Errorf("crane.Manifest by digest: %v", err)
	}
}

func TestPushRejectsInvalidReference(t *testing.T) {
	img, err := Build(OperatorEntrypoint, []byte("operator"), "amd64", created)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Push(context.Background(), "Not A Ref", img, nil); err == nil {
		t.Fatal("Push accepted an invalid reference")
	}
}

// TestPushWithBasicAuth pushes to a registry requiring Basic
// nologin/s3cret, like the private Scaleway registry.
func TestPushWithBasicAuth(t *testing.T) {
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "nologin" || p != "s3cret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="jazo-test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reg.ServeHTTP(w, r)
	}))
	defer srv.Close()
	ref := strings.TrimPrefix(srv.URL, "http://") + "/jazo-lab/jazo/operator:v0.1.0"
	img, err := Build(OperatorEntrypoint, []byte("operator"), "amd64", created)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Push(context.Background(), ref, img, nil); err == nil {
		t.Fatal("anonymous push accepted by a registry requiring authentication")
	}
	auth := &authn.Basic{Username: "nologin", Password: "s3cret"}
	if _, err := Push(context.Background(), ref, img, auth); err != nil {
		t.Fatalf("Push with credentials: %v", err)
	}
	if _, err := crane.Digest(ref, crane.Insecure, crane.WithAuth(auth)); err != nil {
		t.Errorf("pushed image not found: %v", err)
	}
}
