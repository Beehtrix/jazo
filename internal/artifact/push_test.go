// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package artifact

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-containerregistry/pkg/registry"
)

// TestPush_isReproducible stages the same tree twice, into two fresh
// directories a second apart (other file times), and pushes each under its
// own tag: the digest must not change (jazo upgrade compares it with the
// revision Flux applied).
func TestPush_isReproducible(t *testing.T) {
	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	src := fstest.MapFS{
		"platform-core/kustomization.yaml":       {Data: []byte("resources: [apps]\n")},
		"platform-core/apps/kustomization.yaml":  {Data: []byte("resources: []\n")},
		"platform-core/clusters/local/flux.yaml": {Data: []byte("kind: Kustomization\n")},
	}
	stage := func() string {
		dir := t.TempDir()
		if _, err := Stage(src, "platform-core", dir); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	m := Meta{Source: "jazo.ai/platform", Revision: "v0.1.0", Annotations: map[string]string{"ai.jazo.operator.digest": "sha256:1"}}
	ctx := context.Background()
	first, err := Push(ctx, stage(), host+"/jazo/platform-core:a", m, nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // file times and the default creation time have a one-second resolution
	dir := stage()
	second, err := Push(ctx, dir, host+"/jazo/platform-core:b", m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if digestOf(first) != digestOf(second) {
		t.Errorf("digests differ: %s, %s", first, second)
	}
	m.Annotations = map[string]string{"ai.jazo.operator.digest": "sha256:2"}
	third, err := Push(ctx, dir, host+"/jazo/platform-core:c", m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if digestOf(third) == digestOf(first) {
		t.Errorf("the annotations do not change the digest: %s", third)
	}
}

func digestOf(ref string) string { return ref[strings.LastIndex(ref, "@")+1:] }
