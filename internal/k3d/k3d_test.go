// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package k3d

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jazo.ai/platform/internal/execx"
)

func TestCreateCluster_args(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		"k3d cluster create jazo --registry-use k3d-jazo-registry:5000 -p 127.0.0.1:8080:80@loadbalancer -p 127.0.0.1:8443:443@loadbalancer --k3s-arg --disable=traefik@server:* --wait --timeout 5m": {},
	}}
	c := &Client{R: f}
	err := c.CreateCluster(context.Background(), "jazo", ClusterOptions{RegistryName: "jazo-registry", HTTPPort: 8080, HTTPSPort: 8443})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"k3d", "cluster", "create", "jazo", "--registry-use", "k3d-jazo-registry:5000",
		"-p", "127.0.0.1:8080:80@loadbalancer", "-p", "127.0.0.1:8443:443@loadbalancer",
		"--k3s-arg", "--disable=traefik@server:*", "--wait", "--timeout", "5m"}
	if !reflect.DeepEqual(f.Calls[0], want) {
		t.Fatalf("got %v, want %v", f.Calls[0], want)
	}
}

func TestCreateRegistry_args(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{"k3d registry create jazo-registry --port 127.0.0.1:5111": {}}}
	if err := (&Client{R: f}).CreateRegistry(context.Background(), "jazo-registry", 5111); err != nil {
		t.Fatal(err)
	}
	want := []string{"k3d", "registry", "create", "jazo-registry", "--port", "127.0.0.1:5111"}
	if !reflect.DeepEqual(f.Calls[0], want) {
		t.Fatalf("got %v, want %v", f.Calls[0], want)
	}
}

func TestRegistryExists_parsesList(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		"k3d registry list -o json": {Stdout: `[{"name":"k3d-jazo-registry"},{"name":"k3d-other"}]`},
	}}
	c := &Client{R: f}
	ok, err := c.RegistryExists(context.Background(), "jazo-registry")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	ok, err = c.RegistryExists(context.Background(), "missing")
	if err != nil || ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestClusterExists_false_whenAbsent(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{"k3d cluster list -o json": {Stdout: `[]`}}}
	ok, err := (&Client{R: f}).ClusterExists(context.Background(), "jazo")
	if err != nil || ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestClusterExists_true(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{"k3d cluster list -o json": {Stdout: `[{"name":"jazo"}]`}}}
	ok, err := (&Client{R: f}).ClusterExists(context.Background(), "jazo")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestClusterExists_invalidJSON(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{"k3d cluster list -o json": {Stdout: `nope`}}}
	if _, err := (&Client{R: f}).ClusterExists(context.Background(), "jazo"); err == nil {
		t.Fatal("expected error")
	}
}

func TestRunError_includesStderr(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		"k3d registry create r --port 127.0.0.1:1": {Stderr: "port already allocated", Err: errors.New("exit status 1")},
	}}
	err := (&Client{R: f}).CreateRegistry(context.Background(), "r", 1)
	if err == nil || !strings.Contains(err.Error(), "port already allocated") || !strings.Contains(err.Error(), "registry create") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWriteKubeconfig(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{"k3d kubeconfig get jazo": {Stdout: "apiVersion: v1\n"}}}
	path := filepath.Join(t.TempDir(), "sub", "kubeconfig")
	if err := (&Client{R: f}).WriteKubeconfig(context.Background(), "jazo", path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "apiVersion: v1\n" {
		t.Fatalf("content=%q err=%v", b, err)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v", st.Mode().Perm())
	}
}

func TestHelpers(t *testing.T) {
	if got := RegistryInClusterHost("jazo-registry"); got != "k3d-jazo-registry:5000" {
		t.Fatal(got)
	}
	if got := RegistryHostAddr(5111); got != "localhost:5111" {
		t.Fatal(got)
	}
}
