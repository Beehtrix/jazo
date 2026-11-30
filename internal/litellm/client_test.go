// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package litellm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, Key: "sk-test"}
}

func body(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func checkReq(t *testing.T, r *http.Request, method, path string) {
	t.Helper()
	if r.Method != method || r.URL.Path != path {
		t.Fatalf("got %s %s want %s %s", r.Method, r.URL.Path, method, path)
	}
	if r.Header.Get("Authorization") != "Bearer sk-test" {
		t.Fatalf("auth header %q", r.Header.Get("Authorization"))
	}
}

func TestLiteLLM_Health(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "GET", "/health/liveliness")
		w.WriteHeader(200)
	})
	if err := c.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	if err := c.Health(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}

func TestLiteLLM_Models(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "GET", "/v1/models")
		_, _ = w.Write([]byte(`{"data":[{"id":"a"},{"id":"b"}]}`))
	})
	ids, err := c.Models(context.Background())
	if err != nil || !reflect.DeepEqual(ids, []string{"a", "b"}) {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
}

func TestLiteLLM_Chat(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "POST", "/v1/chat/completions")
		b := body(t, r)
		msgs, _ := b["messages"].([]any)
		if b["model"] != "m" || b["max_tokens"] != float64(32) || len(msgs) != 1 {
			t.Fatalf("body %v", b)
		}
		m := msgs[0].(map[string]any)
		if m["role"] != "user" || m["content"] != "hi" {
			t.Fatalf("msg %v", m)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hello"}}]}`))
	})
	out, err := c.Chat(context.Background(), "m", "hi")
	if err != nil || out != "hello" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"choices":[]}`)) })
	if _, err := c.Chat(context.Background(), "m", "hi"); err == nil {
		t.Fatal("expected error on empty choices")
	}
}

func TestLiteLLM_Models_unauthorized(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error":{"message":"Authentication Error"}}`))
		})
		_, err := c.Models(context.Background())
		if !IsUnauthorized(err) || !strings.Contains(err.Error(), "Authentication Error") {
			t.Errorf("status %d: err = %v, IsUnauthorized = %v", code, err, IsUnauthorized(err))
		}
	}
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	if _, err := c.Models(context.Background()); err == nil || IsUnauthorized(err) {
		t.Errorf("500 must be an error but not unauthorized: %v", err)
	}
}
