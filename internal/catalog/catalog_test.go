// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package catalog_test

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"jazo.ai/platform/internal/catalog"
)

const (
	committedCatalog = "../../platform-core/models/catalog.yaml"
	versionsFile     = "../../platform-core/VERSIONS.md"
	j1Model          = "qwen2.5-0.5b-instruct"
	embedModel       = "bge-m3"
)

// versionsSHA256 returns the SHA-256 that VERSIONS.md records for model.
func versionsSHA256(t *testing.T, model string) string {
	t.Helper()
	b, err := os.ReadFile(versionsFile)
	if err != nil {
		t.Fatal(err)
	}
	sha := regexp.MustCompile("`([0-9a-f]{64})`")
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "| `"+model+"`") {
			continue
		}
		if m := sha.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	t.Fatalf("%s: no SHA-256 row for %s", versionsFile, model)
	return ""
}

func TestCatalogLoadsJ1Entry(t *testing.T) {
	c, err := catalog.LoadFile(committedCatalog)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := c.Get(j1Model)
	if !ok {
		t.Fatalf("entry %s not found", j1Model)
	}
	want := catalog.Entry{
		Name:         j1Model,
		Runtime:      "llamacpp",
		Task:         catalog.TaskChat,
		File:         "qwen2.5-0.5b-instruct-q4_k_m.gguf",
		URL:          "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf",
		SHA256:       versionsSHA256(t, j1Model),
		License:      "Apache-2.0",
		CacheSizeGiB: 2,
		// What the gateway sends when a caller sets no answer length.
		DefaultMaxTokens: 1024,
	}
	if e != want {
		t.Errorf("entry = %+v\nwant    %+v", e, want)
	}
	if _, ok := c.Get("no-such-model"); ok {
		t.Error("Get found an entry that is not in the catalog")
	}
}

// The embedding model of the RAG (J2d): a multilingual GGUF whose URL pins a
// Hugging Face revision (a commit, never a branch), so the file behind the
// SHA-256 cannot move.
func TestCatalogLoadsEmbeddingEntry(t *testing.T) {
	c, err := catalog.LoadFile(committedCatalog)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := c.Get(embedModel)
	if !ok {
		t.Fatalf("entry %s not found", embedModel)
	}
	want := catalog.Entry{
		Name:         embedModel,
		Runtime:      "llamacpp",
		Task:         catalog.TaskEmbed,
		File:         "bge-m3-q8_0.gguf",
		URL:          "https://huggingface.co/ggml-org/bge-m3-Q8_0-GGUF/resolve/9eba04c5d75ba5a1595e45de734d36bef4e5cb98/bge-m3-q8_0.gguf",
		SHA256:       versionsSHA256(t, embedModel),
		License:      "MIT",
		CacheSizeGiB: 2,
	}
	if e != want {
		t.Errorf("entry = %+v\nwant    %+v", e, want)
	}
	if !regexp.MustCompile(`^https://huggingface\.co/[^/]+/[^/]+/resolve/[0-9a-f]{40}/`).MatchString(e.URL) {
		t.Errorf("URL %s does not pin a revision commit", e.URL)
	}
}

func TestCatalogDefaultsAndValidation(t *testing.T) {
	const sha = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	good := `kind: ModelCatalog
models:
  - name: m
    source:
      url: https://example.com/a/m.gguf?download=1
      sha256: ` + sha + `
    cacheSizeGiB: 5
`
	c, err := catalog.Load(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := c.Get("m"); e.File != "m.gguf" || e.CacheSizeGiB != 5 || e.Task != catalog.TaskChat {
		t.Errorf("entry = %+v, want file m.gguf (URL basename), cacheSizeGiB 5 and task chat", e)
	}
	embed := strings.Replace(good, "cacheSizeGiB: 5", "cacheSizeGiB: 5\n    task: embed", 1)
	if c, err := catalog.Load(strings.NewReader(embed)); err != nil {
		t.Errorf("task embed: %v", err)
	} else if e, _ := c.Get("m"); e.Task != catalog.TaskEmbed {
		t.Errorf("task = %q, want embed", e.Task)
	}

	for name, doc := range map[string]string{
		"wrong kind":    strings.Replace(good, "ModelCatalog", "Other", 1),
		"bad sha256":    strings.Replace(good, sha, "abc", 1),
		"missing url":   strings.Replace(good, "url: https://example.com/a/m.gguf?download=1", "url: ''", 1),
		"file in path":  strings.Replace(good, "sha256: "+sha, "sha256: "+sha+"\n      file: ../x", 1),
		"duplicate":     good + "  - name: m\n    source: {url: https://e.com/m.gguf, sha256: " + sha + "}\n",
		"slash in name": strings.Replace(good, "name: m", "name: acme/m", 1),
		"empty name":    strings.Replace(good, "name: m", "name: ''", 1),
		"unknown field": strings.Replace(good, "cacheSizeGiB: 5", "cacheSizeGB: 5", 1),
		"unknown task":  strings.Replace(good, "cacheSizeGiB: 5", "cacheSizeGiB: 5\n    task: rerank", 1),
	} {
		if _, err := catalog.Load(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: Load accepted\n%s", name, doc)
		}
	}
}

func TestCatalogEntriesSortedByName(t *testing.T) {
	doc := `apiVersion: jazo.ai/v1alpha1
kind: ModelCatalog
models:
  - name: zeta
    source: {url: "https://example.com/z.gguf", sha256: "` + strings.Repeat("a", 64) + `"}
  - name: alpha
    source: {url: "https://example.com/a.gguf", sha256: "` + strings.Repeat("b", 64) + `"}
`
	c, err := catalog.Load(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range c.Entries() {
		names = append(names, e.Name)
	}
	if strings.Join(names, ",") != "alpha,zeta" {
		t.Errorf("Entries() names = %v, want [alpha zeta]", names)
	}
	if len((catalog.Catalog{}).Entries()) != 0 {
		t.Error("zero Catalog must have no entries")
	}
}

const rev = "b25037543e9394b818fdfca67ab2a00ecc7dd641"

// vllmDoc is a valid vLLM entry; the table cases below break one thing each.
const vllmDoc = `kind: ModelCatalog
models:
  - name: v
    runtime: vllm
    source:
      repo: Qwen/Qwen2.5-7B-Instruct-AWQ
      revision: ` + rev + `
    quantization: awq
    contextLength: 8192
    minGpuMemoryGiB: 10
    cacheSizeGiB: 20
    license: Apache-2.0
`

func TestCatalogVLLMEntry(t *testing.T) {
	c, err := catalog.Load(strings.NewReader(vllmDoc))
	if err != nil {
		t.Fatal(err)
	}
	want := catalog.Entry{
		Name: "v", Runtime: "vllm", Task: catalog.TaskChat,
		Repo: "Qwen/Qwen2.5-7B-Instruct-AWQ", Revision: rev, Quantization: "awq",
		ContextLength: 8192, MinGPUMemoryGiB: 10, CacheSizeGiB: 20, License: "Apache-2.0",
	}
	if e, _ := c.Get("v"); e != want {
		t.Errorf("entry = %+v\nwant    %+v", e, want)
	}
}

func TestCatalogVLLMValidation(t *testing.T) {
	for name, doc := range map[string]string{
		"missing repo":     strings.Replace(vllmDoc, "repo: Qwen/Qwen2.5-7B-Instruct-AWQ", "repo: ''", 1),
		"repo without org": strings.Replace(vllmDoc, "Qwen/Qwen2.5-7B-Instruct-AWQ", "Qwen2.5", 1),
		"missing revision": strings.Replace(vllmDoc, "revision: "+rev, "revision: ''", 1),
		"branch revision":  strings.Replace(vllmDoc, rev, "main", 1),
		"short revision":   strings.Replace(vllmDoc, rev, rev[:39], 1),
		"upper revision":   strings.Replace(vllmDoc, rev, strings.ToUpper(rev), 1),
		"no context":       strings.Replace(vllmDoc, "contextLength: 8192", "contextLength: 0", 1),
		"no gpu memory":    strings.Replace(vllmDoc, "minGpuMemoryGiB: 10", "minGpuMemoryGiB: 0", 1),
		"url on vllm":      strings.Replace(vllmDoc, "    quantization", "      url: https://e.com/m\n    quantization", 1),
		"sha256 on vllm":   strings.Replace(vllmDoc, "    quantization", "      sha256: "+strings.Repeat("a", 64)+"\n    quantization", 1),
	} {
		if _, err := catalog.Load(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: Load accepted\n%s", name, doc)
		}
	}
}

func TestCatalogLlamacppRefusesHuggingFaceFields(t *testing.T) {
	const sha = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	base := `kind: ModelCatalog
models:
  - name: m
    runtime: llamacpp
    source:
      url: https://example.com/m.gguf
      sha256: ` + sha + `
`
	if _, err := catalog.Load(strings.NewReader(base)); err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string]string{
		"repo":         strings.Replace(base, "      sha256", "      repo: a/b\n      sha256", 1),
		"revision":     strings.Replace(base, "      sha256", "      revision: "+rev+"\n      sha256", 1),
		"quantization": base + "    quantization: awq\n",
		"context":      base + "    contextLength: 4096\n",
		"format":       base + "    format: mistral\n",
		"parser":       base + "    reasoningParser: qwen3\n",
		"sequences":    base + "    maxNumSeqs: 64\n",
	} {
		if _, err := catalog.Load(strings.NewReader(doc)); err == nil {
			t.Errorf("%s on llamacpp: Load accepted", name)
		}
	}
}

// A gated entry is listed only: no source is required, and none is read.
func TestCatalogGatedEntryNeedsNoSource(t *testing.T) {
	doc := `kind: ModelCatalog
models:
  - name: g
    runtime: vllm
    gated: true
    license: llama3.1
`
	c, err := catalog.Load(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := c.Get("g"); !e.Gated || e.Repo != "" || e.Task != catalog.TaskChat {
		t.Errorf("entry = %+v", e)
	}
}

// The vLLM serving options are closed values: a weight format, the name of a
// vLLM reasoning parser and a bounded number of parallel sequences, never
// free-form arguments.
func TestCatalogVLLMServingOptions(t *testing.T) {
	doc := strings.Replace(vllmDoc, "    quantization: awq\n", "    format: mistral\n    reasoningParser: openai_gptoss\n    maxNumSeqs: 64\n", 1)
	c, err := catalog.Load(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := c.Get("v")
	if e.Format != catalog.FormatMistral || e.ReasoningParser != "openai_gptoss" || e.MaxNumSeqs != 64 || e.Quantization != "" {
		t.Errorf("entry = %+v, want format mistral, reasoning parser openai_gptoss, 64 sequences, no quantization", e)
	}
	for name, bad := range map[string]string{
		"unknown format":           "    format: gguf\n",
		"parser with a space":      "    reasoningParser: \"qwen3 --trust-remote-code\"\n",
		"parser starting with --":  "    reasoningParser: \"--api-key\"\n",
		"parser in upper case":     "    reasoningParser: Qwen3\n",
		"parser longer than 40":    "    reasoningParser: " + strings.Repeat("a", 41) + "\n",
		"negative sequences":       "    maxNumSeqs: -1\n",
		"sequences above 1024":     "    maxNumSeqs: 1025\n",
		"sequences as a string":    "    maxNumSeqs: \"64 --trust-remote-code\"\n",
		"unknown free-form option": "    extraArgs: [\"--trust-remote-code\"]\n",
	} {
		if _, err := catalog.Load(strings.NewReader(vllmDoc + bad)); err == nil {
			t.Errorf("%s: Load accepted %q", name, bad)
		}
	}
}

func TestCommittedCatalogGPUEntries(t *testing.T) {
	c, err := catalog.LoadFile(committedCatalog)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []catalog.Entry{
		{Name: "qwen2.5-7b-instruct-awq", Repo: "Qwen/Qwen2.5-7B-Instruct-AWQ", Revision: "b25037543e9394b818fdfca67ab2a00ecc7dd641",
			Quantization: "awq", ContextLength: 8192, MinGPUMemoryGiB: 10, CacheSizeGiB: 20, DefaultMaxTokens: 2048},
		{Name: "mistral-7b-instruct-v0.3-awq", Repo: "solidrust/Mistral-7B-Instruct-v0.3-AWQ", Revision: "95b1295ddd1a8673117cdc7bd2a4da2a457bb3f7",
			Quantization: "awq", ContextLength: 8192, MinGPUMemoryGiB: 10, CacheSizeGiB: 20, DefaultMaxTokens: 2048},
		// Measured on the lab (docs/lab.md, 16 Nov 2026): effort low for
		// gpt-oss-20b alone; gpt-oss-120b at low and qwen3.8-27b with its
		// reasoning off answered a logic question wrongly, and keep the
		// default of their engine. The reasoning counts in the answer length:
		// the three reasoning entries share the longer one.
		{Name: "gpt-oss-20b", Repo: "openai/gpt-oss-20b", Revision: "6cee5e81ee83917806bbde320786a8fb61efebee",
			ReasoningParser: "openai_gptoss", ContextLength: 32768, MinGPUMemoryGiB: 16, CacheSizeGiB: 20,
			DefaultMaxTokens: 8192, DefaultReasoningEffort: "low"},
		{Name: "gpt-oss-120b", Repo: "openai/gpt-oss-120b", Revision: "b5c939de8f754692c1647ca79fbf85e8c1e70f8a",
			ReasoningParser: "openai_gptoss", ContextLength: 32768, MinGPUMemoryGiB: 68, CacheSizeGiB: 70, DefaultMaxTokens: 8192},
		{Name: "qwen3.8-27b", Repo: "Qwen/Qwen3.8-27B", Revision: "37561816e66b5b9153b1b64c10968c18c1e6f4a0",
			ReasoningParser: "qwen3", MaxNumSeqs: 64, ContextLength: 32768, MinGPUMemoryGiB: 60, CacheSizeGiB: 60, DefaultMaxTokens: 8192},
		{Name: "mistral-small-3.2-24b-instruct", Repo: "mistralai/Mistral-Small-3.2-24B-Instruct-2506", Revision: "95a6d26c4bfb886c58daf9d3f7332c857cb27b43",
			Format: catalog.FormatMistral, ContextLength: 32768, MinGPUMemoryGiB: 55, CacheSizeGiB: 55, DefaultMaxTokens: 4096},
	} {
		want.Runtime, want.Task, want.License = catalog.RuntimeVLLM, catalog.TaskChat, "Apache-2.0"
		if e, ok := c.Get(want.Name); !ok || e != want {
			t.Errorf("entry %s = %+v\nwant %+v", want.Name, e, want)
		}
	}
	for _, name := range []string{"llama-3.1-8b-instruct", "gemma-2-9b-it"} {
		if e, ok := c.Get(name); !ok || !e.Gated {
			t.Errorf("entry %s = %+v, want a gated entry", name, e)
		}
	}
}

// The serving defaults are what the gateway sends when a caller sets nothing:
// an answer length for any chat entry, a reasoning effort for an entry that
// has a reasoning parser. Both are closed values.
func TestCatalogServingDefaults(t *testing.T) {
	doc := vllmDoc + "    reasoningParser: qwen3\n    defaultMaxTokens: 4096\n    defaultReasoningEffort: low\n"
	c, err := catalog.Load(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := c.Get("v"); e.DefaultMaxTokens != 4096 || e.DefaultReasoningEffort != "low" {
		t.Errorf("entry = %+v, want 4096 default tokens and effort low", e)
	}
	// The whole context is the bound (vllmDoc: 8192): the engine accepts a
	// prompt that leaves less than the default answer length.
	if _, err := catalog.Load(strings.NewReader(vllmDoc + "    defaultMaxTokens: 8192\n")); err != nil {
		t.Errorf("defaultMaxTokens at the context length: %v", err)
	}
	for _, effort := range []string{"none", "low", "medium", "high"} {
		if _, err := catalog.Load(strings.NewReader(vllmDoc + "    reasoningParser: qwen3\n    defaultReasoningEffort: " + effort + "\n")); err != nil {
			t.Errorf("effort %s: %v", effort, err)
		}
	}
	for name, bad := range map[string]string{
		"negative tokens":          "    defaultMaxTokens: -1\n",
		"tokens above the context": "    defaultMaxTokens: 8193\n",
		"tokens as a string":       "    defaultMaxTokens: \"4096\"\n",
		"fractional tokens":        "    defaultMaxTokens: 0.5\n",
		"effort without a parser":  "    defaultReasoningEffort: low\n",
		"unknown effort":           "    reasoningParser: qwen3\n    defaultReasoningEffort: xhigh\n",
		"effort no engine accepts": "    reasoningParser: qwen3\n    defaultReasoningEffort: minimal\n",
		"effort in upper case":     "    reasoningParser: qwen3\n    defaultReasoningEffort: Low\n",
		"effort as a mapping":      "    reasoningParser: qwen3\n    defaultReasoningEffort: {effort: low}\n",
		"tokens on embeddings":     "    task: embed\n    defaultMaxTokens: 512\n",
	} {
		if _, err := catalog.Load(strings.NewReader(vllmDoc + bad)); err == nil {
			t.Errorf("%s: Load accepted %q", name, bad)
		}
	}

	const sha = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	file := "kind: ModelCatalog\nmodels:\n  - name: m\n    runtime: llamacpp\n    source:\n      url: https://example.com/m.gguf\n      sha256: " + sha + "\n"
	c, err = catalog.Load(strings.NewReader(file + "    defaultMaxTokens: 1024\n"))
	if err != nil {
		t.Fatalf("defaultMaxTokens on a llamacpp chat entry: %v", err)
	}
	if e, _ := c.Get("m"); e.DefaultMaxTokens != 1024 {
		t.Errorf("entry = %+v, want 1024 default tokens", e)
	}
	if _, err := catalog.Load(strings.NewReader(file + fmt.Sprintf("    defaultMaxTokens: %d\n", catalog.DefaultMaxTokensLimit))); err != nil {
		t.Errorf("defaultMaxTokens at the limit: %v", err)
	}
	for name, bad := range map[string]string{
		"effort on llamacpp":            "    defaultReasoningEffort: low\n",
		"tokens on llamacpp embeddings": "    task: embed\n    defaultMaxTokens: 512\n",
		"negative tokens on llamacpp":   "    defaultMaxTokens: -5\n",
		// No contextLength bounds a llamacpp entry: the limit does.
		"tokens above the limit": fmt.Sprintf("    defaultMaxTokens: %d\n", catalog.DefaultMaxTokensLimit+1),
		"tokens beyond 32 bits":  "    defaultMaxTokens: 3000000000\n",
	} {
		if _, err := catalog.Load(strings.NewReader(file + bad)); err == nil {
			t.Errorf("%s: Load accepted %q", name, bad)
		}
	}
	gated := "kind: ModelCatalog\nmodels:\n  - name: g\n    runtime: vllm\n    gated: true\n    license: llama3.1\n"
	for name, bad := range map[string]string{
		"tokens on a gated entry": "    defaultMaxTokens: 1024\n",
		"effort on a gated entry": "    reasoningParser: qwen3\n    defaultReasoningEffort: low\n",
	} {
		if _, err := catalog.Load(strings.NewReader(gated + bad)); err == nil {
			t.Errorf("%s: Load accepted %q", name, bad)
		}
	}
}
