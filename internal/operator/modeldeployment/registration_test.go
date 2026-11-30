// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment_test

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator"
	"jazo.ai/platform/internal/operator/modeldeployment"
)

// The ID must not be ambiguous across namespace/name splits: otherwise one
// tenant could re-point or delete the LiteLLM entry of another.
func TestModelIDDistinguishesNamespaceNameSplits(t *testing.T) {
	a := modeldeployment.ModelIDFor("tenant-acme", "a-chat", "x")
	b := modeldeployment.ModelIDFor("tenant-acme-a", "chat", "x")
	c := modeldeployment.ModelIDFor("tenant-acme", "a", "chat-x")
	if a == b || a == c || b == c {
		t.Errorf("colliding IDs: %s %s %s", a, b, c)
	}
	if !regexp.MustCompile(`^md-[0-9a-f]{20}$`).MatchString(a) {
		t.Errorf("ID %q, want md- and 20 hex digits", a)
	}
	if a != modeldeployment.ModelIDFor("tenant-acme", "a-chat", "x") {
		t.Error("ID is not deterministic")
	}
}

// The serving defaults of the catalogue entry go to every LiteLLM model of the
// instance, its aliases included; an entry without default registers none.
// A model already registered with other defaults (the catalogue changed, or
// lost them) is replaced by the wanted one.
func TestServingDefaultsOfTheCatalogueEntryAreRegistered(t *testing.T) {
	const sha = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	cat, err := catalog.Load(strings.NewReader(`kind: ModelCatalog
models:
  - name: thinker
    runtime: vllm
    source: {repo: ` + vllmRepo + `, revision: ` + vllmRevision + `}
    reasoningParser: qwen3
    contextLength: 8192
    minGpuMemoryGiB: 10
    defaultMaxTokens: 2048
    defaultReasoningEffort: low
  - name: plain
    runtime: llamacpp
    source: {url: "https://example.com/plain.gguf", sha256: ` + sha + `}
    defaultMaxTokens: 512
  - name: bare
    runtime: llamacpp
    source: {url: "https://example.com/bare.gguf", sha256: ` + sha + `}
`))
	if err != nil {
		t.Fatal(err)
	}
	env := start(t, withKAI(false), func(o *operator.Options) { o.Catalog = cat })
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)

	// What an older catalogue left in the gateway for the two CPU instances.
	for _, m := range []litellm.Model{
		{ID: id("plain", "plain"), Name: "plain", Provider: "openai", APIBase: "http://plain.jazo-models.svc:8080/v1", MaxTokens: 9999},
		{ID: id("bare", "bare"), Name: "bare", Provider: "openai", APIBase: "http://bare.jazo-models.svc:8080/v1", MaxTokens: 300, ReasoningEffort: "high"},
	} {
		if err := env.LiteLLM.UpsertModel(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}

	create(t, env.Client, newMD("thinker", "thinker", "chat-t"))
	create(t, env.Client, newMD("plain", "plain"))
	create(t, env.Client, newMD("bare", "bare"))
	for _, name := range []string{"thinker", "plain", "bare"} {
		waitMD(t, env.Client, name, isReady)
	}

	type defaults struct {
		tokens int
		effort string
	}
	want := map[string]defaults{
		id("thinker", "thinker"): {2048, "low"},
		id("thinker", "chat-t"):  {2048, "low"},
		id("plain", "plain"):     {512, ""},
		id("bare", "bare"):       {0, ""},
	}
	got := env.LiteLLM.Models()
	if len(got) != len(want) {
		t.Fatalf("LiteLLM models = %+v, want %d models", got, len(want))
	}
	for _, m := range got {
		w, ok := want[m.ID]
		if !ok || m.MaxTokens != w.tokens || m.ReasoningEffort != w.effort {
			t.Errorf("LiteLLM model %+v, want defaults %+v", m, w)
		}
	}
}
