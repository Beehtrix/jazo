// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package litellm

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"jazo.ai/platform/internal/catalog"
)

func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestUpsertTeam_CreatesWhenMissing(t *testing.T) {
	var paths []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/team/info":
			if r.URL.Query().Get("team_id") != "acme" {
				t.Errorf("team_id %q", r.URL.Query().Get("team_id"))
			}
			jsonOut(w, 404, map[string]any{"detail": "not found"})
		case "/team/new":
			checkReq(t, r, "POST", "/team/new")
			b := body(t, r)
			if b["team_id"] != "acme" || b["team_alias"] != "Acme" || b["blocked"] != false {
				t.Errorf("body %v", b)
			}
			if !reflect.DeepEqual(b["models"], []any{"m1"}) {
				t.Errorf("models %v", b["models"])
			}
			jsonOut(w, 200, map[string]any{})
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	})
	if err := c.UpsertTeam(context.Background(), Team{ID: "acme", Alias: "Acme", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(paths, []string{"GET /team/info", "POST /team/new"}) {
		t.Fatalf("paths %v", paths)
	}
}

func TestUpsertTeam_UpdatesWhenExisting(t *testing.T) {
	var paths []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/team/info":
			jsonOut(w, 200, map[string]any{"team_info": map[string]any{"team_id": "acme"}})
		case "/team/update":
			checkReq(t, r, "POST", "/team/update")
			if b := body(t, r); b["team_id"] != "acme" || b["team_alias"] != "Acme" {
				t.Errorf("body %v", b)
			}
			jsonOut(w, 200, map[string]any{})
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	})
	for i := 0; i < 2; i++ { // idempotent on repeated calls
		if err := c.UpsertTeam(context.Background(), Team{ID: "acme", Alias: "Acme"}); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(paths, []string{"/team/info", "/team/update", "/team/info", "/team/update"}) {
		t.Fatalf("paths %v", paths)
	}
}

func TestTeamInfo(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "GET", "/team/info")
		jsonOut(w, 200, map[string]any{"team_info": map[string]any{
			"team_id": "acme", "team_alias": "Acme", "models": []string{"m1"}, "blocked": true,
		}})
	})
	got, err := c.TeamInfo(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	want := Team{ID: "acme", Alias: "Acme", Models: []string{"m1"}, Blocked: true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestDeleteTeam(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "POST", "/team/delete")
		if !reflect.DeepEqual(body(t, r)["team_ids"], []any{"acme"}) {
			t.Errorf("body")
		}
		jsonOut(w, 200, map[string]any{})
	})
	if err := c.DeleteTeam(context.Background(), "acme"); err != nil {
		t.Fatal(err)
	}
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { jsonOut(w, 404, map[string]any{}) })
	if err := c.DeleteTeam(context.Background(), "acme"); err != nil {
		t.Fatalf("404 must be ignored: %v", err)
	}
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { jsonOut(w, 500, map[string]any{}) })
	if err := c.DeleteTeam(context.Background(), "acme"); err == nil {
		t.Fatal("500 must be an error")
	}
}

func TestBlockTeam(t *testing.T) {
	for blocked, path := range map[bool]string{true: "/team/block", false: "/team/unblock"} {
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			checkReq(t, r, "POST", path)
			if body(t, r)["team_id"] != "acme" {
				t.Errorf("body")
			}
			jsonOut(w, 200, map[string]any{})
		})
		if err := c.BlockTeam(context.Background(), "acme", blocked); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCreateKey(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "POST", "/key/generate")
		b := body(t, r)
		if b["team_id"] != "acme" || b["key_alias"] != "ci" || b["duration"] != "30d" ||
			!reflect.DeepEqual(b["models"], []any{"m1"}) {
			t.Errorf("body %v", b)
		}
		jsonOut(w, 200, map[string]any{"key": "sk-new"})
	})
	got, err := c.CreateKey(context.Background(), KeyRequest{TeamID: "acme", Alias: "ci", Models: []string{"m1"}, Duration: "30d"})
	if err != nil || got != "sk-new" {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestCreateKey_OmitsEmptyDuration(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if _, ok := body(t, r)["duration"]; ok {
			t.Error("duration must be omitted")
		}
		jsonOut(w, 200, map[string]any{"key": "sk-new"})
	})
	if _, err := c.CreateKey(context.Background(), KeyRequest{TeamID: "acme", Alias: "ci"}); err != nil {
		t.Fatal(err)
	}
}

func TestKeyInfo(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "GET", "/key/info")
		if r.URL.Query().Get("key") != "sk-x" {
			t.Errorf("key %q", r.URL.Query().Get("key"))
		}
		jsonOut(w, 200, map[string]any{"info": map[string]any{
			"key_alias": "ci", "team_id": "acme", "models": []string{"m1"}, "expires": "2027-01-02T03:04:05Z",
		}})
	})
	got, err := c.KeyInfo(context.Background(), "sk-x")
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	if got.Alias != "ci" || got.TeamID != "acme" || got.Expires == nil || !got.Expires.Equal(exp) {
		t.Fatalf("got %+v", got)
	}
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		jsonOut(w, 200, map[string]any{"info": map[string]any{"key_alias": "ci", "expires": nil}})
	})
	got, err = c.KeyInfo(context.Background(), "sk-x")
	if err != nil || got.Expires != nil {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestDeleteKeyByAlias(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "POST", "/key/delete")
		if !reflect.DeepEqual(body(t, r)["key_aliases"], []any{"ci"}) {
			t.Errorf("body")
		}
		jsonOut(w, 200, map[string]any{})
	})
	if err := c.DeleteKeyByAlias(context.Background(), "ci"); err != nil {
		t.Fatal(err)
	}
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { jsonOut(w, 404, map[string]any{}) })
	if err := c.DeleteKeyByAlias(context.Background(), "ci"); err != nil {
		t.Fatalf("404 must be ignored: %v", err)
	}
}

// fakeModels is a stateful /model/* server used to check idempotence.
type fakeModels struct {
	mu     sync.Mutex
	models map[string]map[string]any // id -> /model/new body
	calls  []string
}

func (f *fakeModels) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/model/info":
			data := []any{}
			for _, m := range f.models {
				data = append(data, map[string]any{
					"model_name": m["model_name"], "litellm_params": m["litellm_params"],
					"model_info": m["model_info"],
				})
			}
			jsonOut(w, 200, map[string]any{"data": data})
		case "/model/new":
			b := body(t, r)
			f.models[b["model_info"].(map[string]any)["id"].(string)] = b
			jsonOut(w, 200, map[string]any{})
		case "/model/delete":
			delete(f.models, body(t, r)["id"].(string))
			jsonOut(w, 200, map[string]any{})
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}
}

func TestUpsertModel_Idempotent(t *testing.T) {
	f := &fakeModels{models: map[string]map[string]any{}}
	c := newTestClient(t, f.handler(t))
	m := Model{ID: "md-ns-chat-a", Name: "chat", Provider: "openai", APIBase: "http://llama:8080/v1", Params: map[string]string{"timeout": "30"}}
	for i := 0; i < 3; i++ {
		if err := c.UpsertModel(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.models) != 1 {
		t.Fatalf("models %v", f.models)
	}
	news := 0
	for _, call := range f.calls {
		if call == "POST /model/new" {
			news++
		}
	}
	if news != 1 {
		t.Fatalf("model/new called %d times: %v", news, f.calls)
	}
	b := f.models["md-ns-chat-a"]
	if b["model_name"] != "chat" {
		t.Errorf("body %v", b)
	}
	p := b["litellm_params"].(map[string]any)
	if p["model"] != "openai/chat" || p["api_base"] != "http://llama:8080/v1" || p["api_key"] != "none" || p["timeout"] != "30" {
		t.Errorf("params %v", p)
	}
}

func TestUpsertModel_ReplacesOnChange(t *testing.T) {
	f := &fakeModels{models: map[string]map[string]any{}}
	c := newTestClient(t, f.handler(t))
	m := Model{ID: "md-1", Name: "chat", Provider: "openai", APIBase: "http://a/v1"}
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	m.APIBase = "http://b/v1"
	f.calls = nil
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /model/info", "POST /model/delete", "POST /model/new"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v", f.calls)
	}
	if got := f.models["md-1"]["litellm_params"].(map[string]any)["api_base"]; got != "http://b/v1" {
		t.Fatalf("api_base %v", got)
	}
}

func TestListModelsAndDeleteModel(t *testing.T) {
	f := &fakeModels{models: map[string]map[string]any{}}
	c := newTestClient(t, f.handler(t))
	m := Model{ID: "md-1", Name: "chat", Provider: "openai", APIBase: "http://a/v1", Params: map[string]string{"timeout": "30"}}
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	got, err := c.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []Model{m}) {
		t.Fatalf("got %+v", got)
	}
	if err := c.DeleteModel(context.Background(), "md-1"); err != nil {
		t.Fatal(err)
	}
	if len(f.models) != 0 {
		t.Fatal("not deleted")
	}
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { jsonOut(w, 404, map[string]any{}) })
	if err := c.DeleteModel(context.Background(), "md-1"); err != nil {
		t.Fatalf("404 must be ignored: %v", err)
	}
}

func TestErrorClassification(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { jsonOut(w, 503, map[string]any{}) })
	_, err := c.TeamInfo(context.Background(), "x")
	if !IsUnavailable(err) || IsNotFound(err) {
		t.Fatalf("503: %v", err)
	}
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { jsonOut(w, 404, map[string]any{}) })
	_, err = c.TeamInfo(context.Background(), "x")
	if !IsNotFound(err) || IsUnavailable(err) {
		t.Fatalf("404: %v", err)
	}
	dead := &Client{BaseURL: "http://127.0.0.1:1", Key: "k"}
	if _, err = dead.TeamInfo(context.Background(), "x"); !IsUnavailable(err) {
		t.Fatalf("transport: %v", err)
	}
	if IsUnavailable(nil) || IsNotFound(nil) {
		t.Fatal("nil")
	}
}

func TestKeyInfoErrorsNeverContainSecret(t *testing.T) {
	const secret = "sk-very-secret"
	ctx := context.Background()

	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("not json")) })
	if _, err := c.KeyInfo(ctx, secret); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("decode error: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	dead := &Client{BaseURL: "http://" + addr, Key: "k"}
	_, err = dead.KeyInfo(ctx, secret)
	if err == nil || strings.Contains(err.Error(), secret) || !IsUnavailable(err) {
		t.Fatalf("transport error: %v", err)
	}

	c = newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte("failed for key " + r.URL.Query().Get("key")))
	})
	_, err = c.KeyInfo(ctx, secret)
	if err == nil || strings.Contains(err.Error(), secret) || !IsUnavailable(err) {
		t.Fatalf("500: %v", err)
	}
}

func TestUpdateKeyModels(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkReq(t, r, "POST", "/key/update")
		b := body(t, r)
		if b["key"] != "sk-x" || !reflect.DeepEqual(b["models"], []any{"m1", "m2"}) || len(b) != 2 {
			t.Errorf("body %v", b)
		}
		jsonOut(w, 200, map[string]any{"key": "sk-x"})
	})
	if err := c.UpdateKeyModels(context.Background(), "sk-x", []string{"m1", "m2"}); err != nil {
		t.Fatal(err)
	}

	const secret = "sk-very-secret"
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte("no key " + secret))
	})
	err := c.UpdateKeyModels(context.Background(), secret, []string{"m1"})
	if !IsNotFound(err) || strings.Contains(err.Error(), secret) {
		t.Fatalf("404: %v", err)
	}
}

// An embedding model carries model_info.mode; the mode reads back from
// /model/info and a model registered without it is replaced.
func TestUpsertModel_EmbeddingMode(t *testing.T) {
	f := &fakeModels{models: map[string]map[string]any{}}
	c := newTestClient(t, f.handler(t))
	m := Model{ID: "md-e", Name: "embed-default", Provider: "openai", APIBase: "http://e:8080/v1"}
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.models["md-e"]["model_info"].(map[string]any)["mode"]; ok {
		t.Errorf("model_info %v: no mode expected for a chat model", f.models["md-e"]["model_info"])
	}
	m.Mode = ModeEmbedding
	f.calls = nil
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /model/info", "POST /model/delete", "POST /model/new"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want the model replaced", f.calls)
	}
	b := f.models["md-e"]
	if info := b["model_info"].(map[string]any); info["mode"] != "embedding" || info["id"] != "md-e" {
		t.Errorf("model_info %v", info)
	}
	if p := b["litellm_params"].(map[string]any); p["model"] != "openai/embed-default" {
		t.Errorf("litellm_params %v", p)
	}
	got, err := c.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []Model{m}) {
		t.Fatalf("got %+v, want %+v", got, m)
	}
	f.calls = nil
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /model/info"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want no change", f.calls)
	}
}

func TestModelCovers_IgnoresProxyModeWhenUnset(t *testing.T) {
	want := Model{Name: "chat", Provider: "openai", APIBase: "http://a/v1"}
	e := want
	e.Mode = "chat"
	if !ModelCovers(e, want) {
		t.Error("a mode set by the proxy must not force a re-registration")
	}
	want.Mode = ModeEmbedding
	if ModelCovers(e, want) {
		t.Error("a different mode must force a re-registration")
	}
}

// A vLLM server answers only to its served model name: Upstream is sent as
// litellm_params.model after the provider, read back by ListModels, and a
// changed upstream forces a re-registration. An empty Upstream means Name.
func TestUpsertModel_Upstream(t *testing.T) {
	f := &fakeModels{models: map[string]map[string]any{}}
	c := newTestClient(t, f.handler(t))
	m := Model{ID: "md-v", Name: "chat-a", Provider: "hosted_vllm", Upstream: "qwen", APIBase: "http://qwen:8000/v1"}
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if p := f.models["md-v"]["litellm_params"].(map[string]any); p["model"] != "hosted_vllm/qwen" {
		t.Errorf("litellm_params %v, want model hosted_vllm/qwen", p)
	}
	got, err := c.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []Model{m}) {
		t.Fatalf("got %+v, want %+v", got, m)
	}
	if !ModelCovers(got[0], m) {
		t.Error("the registered model must cover itself")
	}
	other := m
	other.Upstream = "other"
	if ModelCovers(got[0], other) {
		t.Error("a different upstream must force a re-registration")
	}
	same := Model{Name: "chat", Provider: "openai", APIBase: "http://a/v1"}
	explicit := same
	explicit.Upstream = "chat"
	if !ModelCovers(same, explicit) || !ModelCovers(explicit, same) {
		t.Error("an empty upstream must equal the name")
	}
}

// The serving defaults of a model are litellm_params the proxy applies when a
// caller sets nothing: max_tokens goes out as a JSON number (a string is not
// an answer length for the engine) and reasoning_effort as a string. Both are
// read back, and compared exactly: a default changed or removed in the
// catalogue must change or leave the proxy.
func TestUpsertModel_ServingDefaults(t *testing.T) {
	f := &fakeModels{models: map[string]map[string]any{}}
	c := newTestClient(t, f.handler(t))
	m := Model{ID: "md-d", Name: "chat-a", Provider: "hosted_vllm", Upstream: "qwen", APIBase: "http://qwen:8000/v1",
		MaxTokens: 4096, ReasoningEffort: "low"}
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	p := f.models["md-d"]["litellm_params"].(map[string]any)
	if p["max_tokens"] != float64(4096) || p["reasoning_effort"] != "low" {
		t.Errorf("litellm_params %v, want max_tokens 4096 (a number) and reasoning_effort low", p)
	}
	got, err := c.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []Model{m}) {
		t.Fatalf("got %+v, want %+v", got, m)
	}
	f.calls = nil
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /model/info"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want no change", f.calls)
	}

	for name, next := range map[string]Model{
		"changed tokens": {MaxTokens: 2048, ReasoningEffort: "low"},
		"removed tokens": {ReasoningEffort: "low"},
		"changed effort": {MaxTokens: 4096, ReasoningEffort: "none"},
		"removed effort": {MaxTokens: 4096},
		"no default":     {},
	} {
		want := m
		want.MaxTokens, want.ReasoningEffort = next.MaxTokens, next.ReasoningEffort
		if ModelCovers(got[0], want) {
			t.Errorf("%s: the registered model must not cover %+v", name, want)
		}
	}
	bare := m
	bare.MaxTokens, bare.ReasoningEffort = 0, ""
	if ModelCovers(bare, m) {
		t.Error("a model registered without defaults must not cover one with defaults")
	}

	// Removing the defaults replaces the deployment, and the new one carries
	// neither parameter.
	f.calls = nil
	if err := c.UpsertModel(context.Background(), bare); err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /model/info", "POST /model/delete", "POST /model/new"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want the model replaced", f.calls)
	}
	p = f.models["md-d"]["litellm_params"].(map[string]any)
	if _, ok := p["max_tokens"]; ok {
		t.Errorf("litellm_params %v, want no max_tokens", p)
	}
	if _, ok := p["reasoning_effort"]; ok {
		t.Errorf("litellm_params %v, want no reasoning_effort", p)
	}
}

// A max_tokens the proxy holds in a form UpsertModel never writes (a string, a
// fraction, zero or less) covers nothing, not even a model without default:
// the next upsert replaces it.
// The largest default the catalogue accepts is written, read back and left in
// place: a value the client could not read back would be replaced at every
// reconciliation.
func TestUpsertModel_LargestCatalogueDefaultIsLeftInPlace(t *testing.T) {
	f := &fakeModels{models: map[string]map[string]any{}}
	c := newTestClient(t, f.handler(t))
	m := Model{ID: "md-l", Name: "chat", Provider: "openai", APIBase: "http://a/v1", MaxTokens: catalog.DefaultMaxTokensLimit}
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if err := c.UpsertModel(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /model/info"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want no change", f.calls)
	}
}

func TestListModels_UnusableMaxTokensIsNeverCovered(t *testing.T) {
	for name, v := range map[string]any{"string": "4096", "fraction": 0.5, "zero": 0, "negative": -3, "huge": 1e12, "bool": true} {
		f := &fakeModels{models: map[string]map[string]any{"md-x": {
			"model_name":     "chat",
			"litellm_params": map[string]any{"model": "openai/chat", "api_base": "http://a/v1", "max_tokens": v},
			"model_info":     map[string]any{"id": "md-x"},
		}}}
		c := newTestClient(t, f.handler(t))
		got, err := c.ListModels(context.Background())
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %v %+v", name, err, got)
		}
		for _, want := range []Model{
			{Name: "chat", Provider: "openai", APIBase: "http://a/v1"},
			{Name: "chat", Provider: "openai", APIBase: "http://a/v1", MaxTokens: 4096},
		} {
			if ModelCovers(got[0], want) {
				t.Errorf("%s: %+v must not cover %+v", name, got[0], want)
			}
		}
	}
}
