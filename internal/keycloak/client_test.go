// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package keycloak

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"
)

// fakeKC is a minimal stateful Keycloak: a token endpoint and a group tree.
type fakeKC struct {
	t      *testing.T
	mu     sync.Mutex
	tokens int
	expiry int // expires_in handed out
	groups map[string]*group
	next   int
	calls  []string
	bodies []string // raw bodies of the group creations
}

type group struct {
	ID, Name, Parent string
}

func newFake(t *testing.T) (*fakeKC, *Client) {
	f := &fakeKC{t: t, expiry: 300, groups: map[string]*group{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, NewClient(srv.URL, "jazo", "admin", "pw")
}

func (f *fakeKC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/realms/master/protocol/openid-connect/token" {
		_ = r.ParseForm()
		for k, v := range map[string]string{"grant_type": "password", "client_id": "admin-cli", "username": "admin", "password": "pw"} {
			if r.PostForm.Get(k) != v {
				f.t.Errorf("token form %s=%q", k, r.PostForm.Get(k))
			}
		}
		f.tokens++
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok" + string(rune('0'+f.tokens)), "expires_in": f.expiry})
		return
	}
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer tok"+string(rune('0'+f.tokens)) {
		f.t.Errorf("auth %q with %d tokens issued", r.Header.Get("Authorization"), f.tokens)
	}
	const base = "/admin/realms/jazo/groups"
	switch {
	case r.Method == "GET" && r.URL.Path == base:
		if r.URL.Query().Get("exact") != "true" {
			f.t.Errorf("exact missing")
		}
		out := []any{}
		for _, g := range f.groups {
			// Keycloak returns the matching top-level group with its subtree.
			if g.Parent == "" && g.Name == r.URL.Query().Get("search") {
				out = append(out, map[string]any{"id": g.ID, "name": g.Name})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == "POST" && r.URL.Path == base:
		f.create(w, r, "", base)
	case r.Method == "POST" && len(r.URL.Path) > len(base)+1 && hasSuffix(r.URL.Path, "/children"):
		parent := r.URL.Path[len(base)+1 : len(r.URL.Path)-len("/children")]
		if f.groups[parent] == nil {
			w.WriteHeader(404)
			return
		}
		f.create(w, r, parent, base)
	case r.Method == "GET" && len(r.URL.Path) > len(base)+1 && hasSuffix(r.URL.Path, "/children"):
		parent := r.URL.Path[len(base)+1 : len(r.URL.Path)-len("/children")]
		out := []any{}
		for _, g := range f.groups {
			if g.Parent == parent {
				out = append(out, map[string]any{"id": g.ID, "name": g.Name})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == "DELETE":
		id := r.URL.Path[len(base)+1:]
		if f.groups[id] == nil {
			w.WriteHeader(404)
			return
		}
		delete(f.groups, id)
		w.WriteHeader(204)
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}
}

func hasSuffix(s, suf string) bool { return len(s) >= len(suf) && s[len(s)-len(suf):] == suf }

func (f *fakeKC) create(w http.ResponseWriter, r *http.Request, parent, base string) {
	raw, _ := io.ReadAll(r.Body)
	f.bodies = append(f.bodies, string(raw))
	var b map[string]any
	_ = json.Unmarshal(raw, &b)
	// Keycloak 26 treats any id in the body (even "") as "move this existing group".
	if _, ok := b["id"]; ok {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":"Could not find child by id"}`))
		return
	}
	name, _ := b["name"].(string)
	f.next++
	id := "id" + string(rune('0'+f.next))
	f.groups[id] = &group{ID: id, Name: name, Parent: parent}
	w.Header().Set("Location", "http://kc"+base+"/"+id)
	w.WriteHeader(201)
}

func TestEnsureGroup_CreatesParentsAndIsIdempotent(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	id1, err := c.EnsureGroup(ctx, "tenants/acme")
	if err != nil {
		t.Fatal(err)
	}
	id2, err := c.EnsureGroup(ctx, "tenants/acme")
	if err != nil {
		t.Fatal(err)
	}
	if id1 == "" || id1 != id2 {
		t.Fatalf("ids %q %q", id1, id2)
	}
	if len(f.groups) != 2 {
		t.Fatalf("groups %v", f.groups)
	}
	if g := f.groups[id1]; g.Name != "acme" || f.groups[g.Parent].Name != "tenants" {
		t.Fatalf("tree %+v", g)
	}
	// A second child reuses the existing parent.
	if _, err := c.EnsureGroup(ctx, "tenants/globex"); err != nil {
		t.Fatal(err)
	}
	if len(f.groups) != 3 {
		t.Fatalf("groups %v", f.groups)
	}
}

func TestEnsureGroup_createBodiesCarryOnlyTheName(t *testing.T) {
	f, c := newFake(t)
	if _, err := c.EnsureGroup(context.Background(), "tenants/acme"); err != nil {
		t.Fatalf("EnsureGroup: %v", err)
	}
	want := []string{`{"name":"tenants"}`, `{"name":"acme"}`}
	if !reflect.DeepEqual(f.bodies, want) {
		t.Fatalf("create bodies = %q, want %q", f.bodies, want)
	}
	if !reflect.DeepEqual(f.calls[len(f.calls)-1], "POST /admin/realms/jazo/groups/id1/children") {
		t.Fatalf("child not created under the parent: %v", f.calls)
	}
}

func TestGroupExistsAndDelete(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	if ok, err := c.GroupExists(ctx, "tenants/acme"); err != nil || ok {
		t.Fatalf("before: %v %v", ok, err)
	}
	id, err := c.EnsureGroup(ctx, "tenants/acme")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := c.GroupExists(ctx, "tenants/acme"); err != nil || !ok {
		t.Fatalf("after: %v %v", ok, err)
	}
	if err := c.DeleteGroup(ctx, "tenants/acme"); err != nil {
		t.Fatal(err)
	}
	if f.groups[id] != nil {
		t.Fatal("not deleted")
	}
	if err := c.DeleteGroup(ctx, "tenants/acme"); err != nil {
		t.Fatalf("missing group must be ignored: %v", err)
	}
	if ok, _ := c.GroupExists(ctx, "tenants/acme"); ok {
		t.Fatal("still exists")
	}
}

func TestTokenReusedThenRenewedAfterExpiry(t *testing.T) {
	f, c := newFake(t)
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := c.GroupExists(ctx, "tenants/acme"); err != nil {
			t.Fatal(err)
		}
	}
	if f.tokens != 1 {
		t.Fatalf("token requested %d times, want 1", f.tokens)
	}
	now = now.Add(280 * time.Second) // 20 s left, below the 30 s margin
	if _, err := c.GroupExists(ctx, "tenants/acme"); err != nil {
		t.Fatal(err)
	}
	if f.tokens != 2 {
		t.Fatalf("token requested %d times, want 2", f.tokens)
	}
}

func TestUnavailableAndNotFoundClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/realms/master/protocol/openid-connect/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "t", "expires_in": 300})
			return
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "jazo", "admin", "pw")
	_, err := c.GroupExists(context.Background(), "tenants/acme")
	if !IsUnavailable(err) || IsNotFound(err) {
		t.Fatalf("503: %v", err)
	}
	down := NewClient("http://127.0.0.1:1", "jazo", "admin", "pw")
	if _, err = down.GroupExists(context.Background(), "tenants/acme"); !IsUnavailable(err) {
		t.Fatalf("transport: %v", err)
	}
	nf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/realms/master/protocol/openid-connect/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "t", "expires_in": 300})
			return
		}
		w.WriteHeader(404)
	}))
	defer nf.Close()
	_, err = NewClient(nf.URL, "jazo", "admin", "pw").EnsureGroup(context.Background(), "tenants/acme")
	if !IsNotFound(err) {
		t.Fatalf("404: %v", err)
	}
}

func TestBadPathRejected(t *testing.T) {
	_, c := newFake(t)
	for _, p := range []string{"", "/", "a//b"} {
		if _, err := c.EnsureGroup(context.Background(), p); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
}

func TestCreateGroupWithoutLocationHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/realms/master/protocol/openid-connect/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "t", "expires_in": 300})
		case r.Method == "GET":
			_, _ = w.Write([]byte("[]"))
		default:
			w.WriteHeader(201)
		}
	}))
	defer srv.Close()
	if _, err := NewClient(srv.URL, "jazo", "admin", "pw").EnsureGroup(context.Background(), "tenants"); err == nil {
		t.Fatal("expected error for missing Location header")
	}
}
